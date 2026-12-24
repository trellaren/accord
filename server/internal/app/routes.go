package app

import (
	"context"
	"io/fs"
	"net/http"
	"strings"
)

// authed is a handler for a logged-in user. A nil result sends 204.
type authed func(r *http.Request, me *session) (any, error)

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	h := func(pattern string, fn authed) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			me, err := a.authenticate(r)
			if err != nil {
				writeError(w, r, err)
				return
			}
			out, err := fn(r, me)
			switch {
			case err != nil:
				writeError(w, r, err)
			case out == nil:
				w.WriteHeader(http.StatusNoContent)
			default:
				writeJSON(w, http.StatusOK, out)
			}
		})
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.db.PingContext(r.Context()); err != nil {
			writeError(w, r, err)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/config", a.handleConfig)
	mux.HandleFunc("POST /api/auth/register", a.handleRegister)
	mux.HandleFunc("POST /api/auth/login", a.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", a.handleLogout)
	mux.HandleFunc("GET /api/invites/{code}", a.handleInvitePreview)
	mux.HandleFunc("GET /gateway", a.handleGateway)
	mux.HandleFunc("GET /files/{id}/{name}", a.handleDownload)

	h("PATCH /api/me", a.updateMe)
	h("POST /api/me/password", a.changePassword)

	h("POST /api/uploads", a.createUpload)
	h("PUT /api/uploads/{id}", a.writeUpload)
	h("DELETE /api/uploads/{id}", a.cancelUpload)

	h("POST /api/guilds", a.createGuild)
	h("PATCH /api/guilds/{gid}", a.updateGuild)
	h("DELETE /api/guilds/{gid}", a.deleteGuild)
	h("POST /api/guilds/{gid}/leave", a.leaveGuild)
	h("POST /api/guilds/{gid}/channels", a.createChannel)
	h("PUT /api/guilds/{gid}/channels", a.arrangeChannels)
	h("POST /api/guilds/{gid}/roles", a.createRole)
	h("PUT /api/guilds/{gid}/roles", a.arrangeRoles)
	h("PATCH /api/guilds/{gid}/roles/{rid}", a.updateRole)
	h("DELETE /api/guilds/{gid}/roles/{rid}", a.deleteRole)
	h("PATCH /api/guilds/{gid}/members/{uid}", a.updateMember)
	h("DELETE /api/guilds/{gid}/members/{uid}", a.kickMember)
	h("GET /api/guilds/{gid}/bans", a.listBans)
	h("PUT /api/guilds/{gid}/bans/{uid}", a.banMember)
	h("DELETE /api/guilds/{gid}/bans/{uid}", a.unbanMember)
	h("POST /api/guilds/{gid}/emojis", a.createEmoji)
	h("DELETE /api/guilds/{gid}/emojis/{eid}", a.deleteEmoji)
	h("GET /api/guilds/{gid}/invites", a.listInvites)
	h("POST /api/guilds/{gid}/invites", a.createInvite)
	h("DELETE /api/guilds/{gid}/invites/{code}", a.deleteInvite)
	h("GET /api/guilds/{gid}/search", a.searchMessages)
	h("POST /api/invites/{code}/join", a.joinGuild)

	h("PATCH /api/channels/{cid}", a.updateChannel)
	h("DELETE /api/channels/{cid}", a.deleteChannel)
	h("PUT /api/channels/{cid}/overwrites/{rid}", a.setOverwrite)
	h("GET /api/channels/{cid}/messages", a.listMessages)
	h("POST /api/channels/{cid}/messages", a.sendMessage)
	h("GET /api/channels/{cid}/pins", a.listPins)
	h("POST /api/channels/{cid}/ack", a.ackChannel)
	h("PATCH /api/messages/{mid}", a.editMessage)
	h("DELETE /api/messages/{mid}", a.deleteMessage)
	h("PUT /api/messages/{mid}/pin", a.pinMessage(true))
	h("DELETE /api/messages/{mid}/pin", a.pinMessage(false))
	h("PUT /api/messages/{mid}/reactions/{emoji}", a.react(true))
	h("DELETE /api/messages/{mid}/reactions/{emoji}", a.react(false))
	h("POST /api/dms", a.openDM)

	h("GET /api/admin/overview", a.adminOverview)
	h("PUT /api/admin/settings", a.adminSettings)
	h("PATCH /api/admin/users/{uid}", a.adminUpdateUser)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeError(w, r, errNotFound) })
	mux.Handle("/", a.webApp())

	// Rejects cross-site writes, which together with SameSite cookies prevents CSRF.
	return securityHeaders(http.NewCrossOriginProtection().Handler(mux))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		// Everything is served from this host: no trackers, ads or CDNs can load.
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; "+
			"style-src 'self' 'unsafe-inline'; connect-src 'self' ws: wss:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

// webApp serves the built client, falling back to index.html for app routes.
func (a *App) webApp() http.Handler {
	files := http.FileServerFS(a.opts.Web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if strings.HasPrefix(p, "assets/") {
			// Asset names contain a content hash.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			files.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		if st, err := fs.Stat(a.opts.Web, p); p != "" && err == nil && !st.IsDir() {
			files.ServeHTTP(w, r)
			return
		}
		index, err := fs.ReadFile(a.opts.Web, "index.html")
		if err != nil {
			http.Error(w, "The web client was not included in this build. Run `make build`.", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(index)
	})
}

func (a *App) handleConfig(w http.ResponseWriter, r *http.Request) {
	s := a.config()
	n, err := a.userCount(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": s.Name, "registration": s.Registration, "needs_setup": n == 0})
}

func (a *App) userCount(ctx context.Context) (n int, err error) {
	err = a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&n)
	return
}
