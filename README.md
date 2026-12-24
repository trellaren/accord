# Accord

Accord is a chat, voice and streaming server you host yourself. It works the way Discord does, without ads, tracking or a paid tier. Everyone on your instance gets every feature, and you set the limits.

It's one program: a Go server with the web client, an SQLite database and the voice server built in. People use it from a browser, on a computer or a phone.

## What you get

- Servers, categories, text and voice channels, roles, per-channel permissions, invites, kicks and bans
- Messages with formatting, replies, edits, reactions, pins, mentions, typing indicators, unread markers and full-text search
- Direct messages with calls
- Voice, camera and screen sharing with sound, per-person volume, automatic quality for viewers on slow connections, push to talk, ping and live stream statistics
- Animated avatars, profile banners, and custom emoji that work in every server and conversation
- Dark, midnight and light themes with any accent colour

### Default limits

Change these under **Settings → Instance**.

| | Default | Can be raised to |
|---|---|---|
| Upload size, per file | 550 MB | whatever fits on your disk |
| Storage per person | unlimited | – |
| Message length | 4,000 characters | 20,000 |
| Streams and cameras | 4K, 60 fps, 50 Mbps | 8K, 240 fps, 200 Mbps |
| Voice channel audio | 128 kbps | 510 kbps, per channel |
| Custom emoji | unlimited | – |

To lift the limits for particular people, yourself included, press **Remove limits** next to their name under **Settings → Users**. They can then upload files of any size that fits on the disk, with no storage limit, and use the highest message and stream settings in the last column. Being an administrator doesn't do this by itself.

A stream only looks as good as the streamer's upload speed and video encoder allow. 4K at 60 fps takes a GPU with hardware encoding and about 40 Mbps of upload.

## Install

You need a machine with Docker that people can reach, and these ports open in its firewall (and forwarded in your router, if it's at home):

| Port | For |
|---|---|
| 80 and 443 TCP | The website |
| 7882 UDP and TCP | Voice, video and streams |

### With a domain (recommended)

Point the domain at your machine, then:

```bash
git clone https://github.com/trellaren/accord.git && cd accord
```

```bash
echo "ACCORD_DOMAIN=chat.example.com" > .env
```

```bash
docker compose up -d --build
```

Accord gets its own certificate from Let's Encrypt. Open `https://chat.example.com` and create your account.

> **Create your account right after installing.** The first account becomes the administrator. After that, new people need an invite link, unless you change that under **Settings → Instance**.

### On a home network, without a domain

Browsers only allow microphones, cameras and screen sharing over HTTPS, so Accord can make its own certificate. Put your machine's LAN address in `.env`:

```bash
printf "ACCORD_TLS=self-signed\nACCORD_PUBLIC_IP=192.168.1.20\n" > .env
```

Each person sees a browser warning the first time they open `https://192.168.1.20`, and has to accept it.

### Behind a reverse proxy

Leave `ACCORD_DOMAIN` and `ACCORD_TLS` unset and set `ACCORD_TRUST_PROXY=true`. Accord then listens on plain HTTP on port 8080. Only do this if people can't reach port 8080 directly, because Accord will believe the addresses the proxy reports.

The proxy has to pass WebSockets through, allow request bodies of at least 64 MB, and set `X-Forwarded-For` and `X-Forwarded-Proto`. If you use the bundled `docker-compose.yml`, add `ACCORD_TRUST_PROXY: "true"` under `environment` and replace the two web ports with `"127.0.0.1:8080:8080"`.

With Caddy this is enough:

```
chat.example.com {
	reverse_proxy localhost:8080
}
```

With nginx:

```nginx
location / {
    proxy_pass http://localhost:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 64m;
    proxy_request_buffering off;
    proxy_read_timeout 1h;
}
```

Voice doesn't go through the proxy. Port 7882 must be reachable directly, and `ACCORD_PUBLIC_IP` must be set to the address people reach the machine on.

### Without Docker

With Go 1.26 and Node 22 or newer, `make build` produces a single `accord` binary for your system. Run it from anywhere. It keeps everything in `./data`.

## Settings

Limits, registration and accounts are managed in the app. The rest are environment variables:

| Variable | Meaning |
|---|---|
| `ACCORD_DOMAIN` | Get a Let's Encrypt certificate for this domain. |
| `ACCORD_TLS=self-signed` | Use HTTPS with a certificate Accord makes itself. |
| `ACCORD_TLS_CERT`, `ACCORD_TLS_KEY` | Use your own certificate files. |
| `ACCORD_PUBLIC_IP` | Addresses or hostnames people reach the machine on, separated by commas. Defaults to `ACCORD_DOMAIN`. Hostnames are looked up again every minute, so dynamic DNS works. |
| `ACCORD_VOICE_PORT` | UDP and TCP port for voice. Default `7882`. |
| `ACCORD_LISTEN` | Web address. Default `:8080`, or `:443` with HTTPS. |
| `ACCORD_TRUST_PROXY=true` | Believe the client address reported by a reverse proxy. |
| `ACCORD_DATA` | Data folder. Default `./data`, or `/data` in Docker. |

The bundled `docker-compose.yml` passes on `ACCORD_DOMAIN`, `ACCORD_TLS` and `ACCORD_PUBLIC_IP`. Add any others under `environment`.

## Voice doesn't connect

1. **Is port 7882 open?** Check both UDP and TCP, in the machine's firewall, in your hosting provider's firewall and in your router.
2. **Does Accord know its address?** In Docker, or behind a router, set `ACCORD_PUBLIC_IP`. For people inside and outside your home network, list both: `ACCORD_PUBLIC_IP=192.168.1.20,home.example.com`.
3. **Is the domain proxied?** Cloudflare's proxy doesn't carry voice traffic. Turn it off for this domain, or set `ACCORD_PUBLIC_IP` to the machine's real address.
4. **Are you on HTTPS?** Browsers hide the microphone from sites opened over plain HTTP, except on `localhost`.

## Bandwidth

Streams go to your server once and from there to each viewer, so three people watching a 20 Mbps stream use 60 Mbps of the server's upload. If that's too much, lower the stream limits under **Settings → Instance**. Nobody receives a stream until they choose to watch it.

**Automatic quality.** Browsers send large streams in up to three sizes: full, half and a quarter of the resolution. The server measures each viewer's connection and sends them the largest size it can carry, so one slow viewer doesn't affect anyone else. Viewers can also pick a size from the menu on the stream. The extra sizes add roughly a quarter to a third to the streamer's upload. If the streamer's computer can't encode them all, only the full size is sent.

## Looking after it

**Backups.** Everything is in the data folder: the database, uploads and certificates. Stop Accord, copy the folder, start it again.

```bash
docker compose stop && docker compose cp accord:/data ./accord-backup && docker compose start
```

**Forgotten password.** An administrator can set a new one under **Settings → Users**. If you're the locked-out administrator:

```bash
docker compose exec accord /accord reset-password YOUR_USERNAME
```

**Updating.** Make a backup, then:

```bash
git pull && docker compose up -d --build
```

## Limitations

- **No end-to-end encryption.** Traffic is encrypted on the way to the server, but whoever runs the server can read messages and files. Voice and video pass through it too.
- Streams and cameras below 540p are sent in one size only, so there's nothing smaller for a slow connection to fall back to.
- Push to talk and other shortcuts only work while the Accord tab has focus.
- Notifications only arrive while Accord is open in a browser.
- There are no bots, threads or message imports from Discord.

## Development

```bash
make dev-server
```

```bash
make dev-web
```

Run them side by side and open <http://localhost:5173>. `make test` runs every check.

- `server/internal/app`: accounts, permissions, messages, uploads and the live event connection
- `server/internal/sfu`: forwards voice and video between people, using [Pion](https://github.com/pion/webrtc)
- `web/src/lib`: client state, connection and calls
- `web/src/components`: the interface

Released into the public domain. See [LICENSE](LICENSE).
