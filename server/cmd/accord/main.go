// Command accord runs a self-hosted Accord instance.
package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/trellaren/accord/server/internal/app"
	"github.com/trellaren/accord/server/internal/sfu"
	"github.com/trellaren/accord/server/internal/webui"
)

const usage = `Accord, a self-hosted chat, voice and streaming server.

Usage:
  accord                          run the server
  accord reset-password USERNAME  set a new password, read from standard input
  accord healthcheck              exit 0 if the local server is healthy

Environment:
  ACCORD_DATA         data directory (default ./data)
  ACCORD_LISTEN       HTTP address (default :8080, or :443 when TLS is on)
  ACCORD_DOMAIN       get a Let's Encrypt certificate for this domain (needs ports 80 and 443)
  ACCORD_TLS          "self-signed" to use HTTPS on a LAN without a domain
  ACCORD_TLS_CERT     certificate file, together with ACCORD_TLS_KEY
  ACCORD_TLS_KEY      private key file
  ACCORD_TRUST_PROXY  "true" when behind a reverse proxy that sets X-Forwarded-For/-Proto
  ACCORD_VOICE_PORT   UDP and TCP port for voice and video (default 7882)
  ACCORD_PUBLIC_IP    comma separated IPs or hostnames people reach this machine on
                      (default: ACCORD_DOMAIN and this machine's own addresses)
`

func main() {
	var err error
	switch arg := strings.Join(os.Args[1:min(len(os.Args), 2)], ""); arg {
	case "", "serve":
		err = serve()
	case "reset-password":
		err = resetPassword()
	case "healthcheck":
		err = healthcheck()
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string) bool {
	b, _ := strconv.ParseBool(env(key, "false"))
	return b
}

func usesTLS() bool {
	return env("ACCORD_DOMAIN", "") != "" || env("ACCORD_TLS", "") != "" || env("ACCORD_TLS_CERT", "") != ""
}

func listenAddr() string {
	if usesTLS() {
		return env("ACCORD_LISTEN", ":443")
	}
	return env("ACCORD_LISTEN", ":8080")
}

func serve() error {
	data := env("ACCORD_DATA", "./data")
	port, err := strconv.Atoi(env("ACCORD_VOICE_PORT", "7882"))
	if err != nil || port < 1 || port > 65535 {
		return errors.New("ACCORD_VOICE_PORT must be a port number")
	}
	var ips []string
	for _, ip := range strings.Split(env("ACCORD_PUBLIC_IP", env("ACCORD_DOMAIN", "")), ",") {
		if ip = strings.TrimSpace(ip); ip != "" {
			ips = append(ips, ip)
		}
	}
	voice, err := sfu.New(sfu.Config{Port: port, PublicIPs: ips, Loopback: envBool("ACCORD_DEV")})
	if err != nil {
		return err
	}
	defer voice.Close()
	a, err := app.New(app.Options{DataDir: data, TrustProxy: envBool("ACCORD_TRUST_PROXY"), Voice: voice, Web: webui.FS()})
	if err != nil {
		return err
	}
	defer a.Close()

	// No read or write timeouts: uploads and downloads may legitimately take hours.
	srv := &http.Server{Addr: listenAddr(), Handler: a.Handler(), ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 2 * time.Minute}
	fail := make(chan error, 2)
	if usesTLS() {
		if srv.TLSConfig, err = tlsConfig(data, fail); err != nil {
			return err
		}
	}
	go func() {
		slog.Info("Accord is running", "listen", srv.Addr, "https", usesTLS(), "voice_port", port, "data", data)
		if usesTLS() {
			fail <- srv.ListenAndServeTLS("", "")
		} else {
			fail <- srv.ListenAndServe()
		}
	}()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-fail:
		return err
	case <-ctx.Done():
		slog.Info("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		return nil
	}
}

func tlsConfig(data string, fail chan<- error) (*tls.Config, error) {
	if domain := env("ACCORD_DOMAIN", ""); domain != "" {
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(domain),
			Cache:      autocert.DirCache(filepath.Join(data, "certs")),
		}
		go func() {
			srv := &http.Server{Addr: ":80", Handler: m.HTTPHandler(nil), ReadHeaderTimeout: 15 * time.Second}
			fail <- fmt.Errorf("listen on port 80 for certificates: %w", srv.ListenAndServe())
		}()
		return m.TLSConfig(), nil
	}
	certFile, keyFile := env("ACCORD_TLS_CERT", ""), env("ACCORD_TLS_KEY", "")
	if certFile == "" {
		if env("ACCORD_TLS", "") != "self-signed" {
			return nil, errors.New(`ACCORD_TLS must be "self-signed" or unset`)
		}
		certFile, keyFile = filepath.Join(data, "certs", "self.crt"), filepath.Join(data, "certs", "self.key")
		if _, err := os.Stat(certFile); os.IsNotExist(err) {
			if err := selfSign(certFile, keyFile); err != nil {
				return nil, fmt.Errorf("create certificate: %w", err)
			}
		}
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
}

func selfSign(certFile, keyFile string) error {
	if err := os.MkdirAll(filepath.Dir(certFile), 0o700); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Accord"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost"},
	}
	for _, addr := range strings.Split(env("ACCORD_PUBLIC_IP", ""), ",") {
		if addr = strings.TrimSpace(addr); net.ParseIP(addr) != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, net.ParseIP(addr))
		} else if addr != "" {
			tmpl.DNSNames = append(tmpl.DNSNames, addr)
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				tmpl.IPAddresses = append(tmpl.IPAddresses, n.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
}

func resetPassword() error {
	if len(os.Args) != 3 {
		return errors.New("usage: accord reset-password USERNAME")
	}
	fmt.Fprint(os.Stderr, "New password: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return err
	}
	if err := app.ResetPassword(env("ACCORD_DATA", "./data"), os.Args[2], strings.TrimRight(line, "\r\n")); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Password changed. All of their devices were logged out; restart the server to close open sessions.")
	return nil
}

func healthcheck() error {
	_, port, err := net.SplitHostPort(listenAddr())
	if err != nil {
		return err
	}
	scheme := "http"
	if usesTLS() {
		scheme = "https"
	}
	c := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
		// Only ever talks to this machine, where the certificate's name won't match.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: env("ACCORD_DOMAIN", "localhost")},
	}}
	res, err := c.Get(scheme + "://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("server answered %s", res.Status)
	}
	return nil
}
