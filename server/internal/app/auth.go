package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	cookieName  = "accord_session"
	sessionLife = 90 * 24 * time.Hour
	bcryptCost  = 11
)

var (
	usernameRE = regexp.MustCompile(`^[a-z0-9_.]{2,32}$`)
	colorRE    = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	statuses   = []string{"online", "idle", "dnd", "invisible"}
)

// session is an authenticated request or gateway connection.
type session struct {
	User
	IsAdmin  bool
	Uncapped bool // Exempt from the instance's limits.
	Status   string
	key      string // Hash of the session token.
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (a *App) authenticate(r *http.Request) (*session, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil, errUnauthorized
	}
	s := &session{key: hashToken(c.Value)}
	now := time.Now()
	var expires int64
	err = a.db.QueryRowContext(r.Context(), "SELECT "+userCols+`, u.is_admin, u.uncapped, u.status, s.expires_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ? AND u.disabled = 0`, s.key, now.Unix()).
		Scan(append(s.User.fields(), &s.IsAdmin, &s.Uncapped, &s.Status, &expires)...)
	if err == sql.ErrNoRows {
		return nil, errUnauthorized
	} else if err != nil {
		return nil, err
	}
	// Extend at most daily, so active people stay logged in.
	if life := now.Add(sessionLife).Unix(); life-expires > 86400 {
		_, err = a.db.ExecContext(r.Context(), "UPDATE sessions SET expires_at = ? WHERE token_hash = ?", life, s.key)
	}
	return s, err
}

func (a *App) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: a.isHTTPS(r),
	})
}

func (a *App) startSession(w http.ResponseWriter, r *http.Request, userID string) error {
	token := randomToken(32)
	_, err := a.db.ExecContext(r.Context(), "INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)",
		hashToken(token), userID, time.Now().Add(sessionLife).Unix())
	if err != nil {
		return err
	}
	a.setCookie(w, r, token, 400*86400) // The server decides when it really expires.
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func hashPassword(pw string) (string, error) {
	if utf8.RuneCountInString(pw) < 8 {
		return "", badRequest("Use a password with at least 8 characters.")
	}
	if len(pw) > 72 {
		return "", badRequest("Use a password no longer than 72 bytes.")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	return string(h), err
}

func (a *App) handleRegister(w http.ResponseWriter, r *http.Request) {
	if err := a.register(w, r); err != nil {
		writeError(w, r, err)
	}
}

func (a *App) register(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Username, Password, Invite string }
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if !a.limits.allow("register:"+a.clientIP(r), 10, time.Minute) {
		return errRateLimited
	}
	display := strings.TrimSpace(in.Username)
	username := strings.ToLower(display)
	if !usernameRE.MatchString(username) {
		return badRequest("Usernames are 2 to 32 letters, numbers, dots or underscores.")
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		return err
	}
	id := newID()
	err = inTx(r.Context(), a.db, func(tx *sql.Tx) error {
		// Counting inside the transaction means exactly one account becomes the admin.
		var users int
		if err := tx.QueryRow("SELECT COUNT(*) FROM users").Scan(&users); err != nil {
			return err
		}
		if users > 0 {
			switch a.config().Registration {
			case "closed":
				return &httpError{http.StatusForbidden, "This instance isn't accepting new accounts."}
			case "invite":
				if _, err := usableInvite(r.Context(), tx, in.Invite); err != nil {
					return &httpError{http.StatusForbidden, "You need a valid invite link to create an account here."}
				}
			}
		}
		var taken int
		if err := tx.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", username).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return &httpError{http.StatusConflict, "That username is taken."}
		}
		_, err := tx.Exec("INSERT INTO users (id, username, display_name, password_hash, is_admin) VALUES (?, ?, ?, ?, ?)",
			id, username, display, hash, users == 0)
		return err
	})
	if err != nil {
		return err
	}
	return a.startSession(w, r, id)
}

// Compared against when the username doesn't exist, so timing doesn't reveal it.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("accord"), bcryptCost)

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := a.login(w, r); err != nil {
		writeError(w, r, err)
	}
}

func (a *App) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Username, Password string }
	if err := readJSON(r, &in); err != nil {
		return err
	}
	username := strings.ToLower(strings.TrimSpace(in.Username))
	// Keyed by address and account together, so an attacker can't lock someone out.
	ip := a.clientIP(r)
	if !a.limits.allow("login:"+ip, 30, 10*time.Second) || !a.limits.allow("login:"+ip+":"+username, 8, 30*time.Second) {
		return errRateLimited
	}
	var id, hash string
	var disabled bool
	err := a.db.QueryRowContext(r.Context(), "SELECT id, password_hash, disabled FROM users WHERE username = ?", username).
		Scan(&id, &hash, &disabled)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if id == "" {
		hash = string(dummyHash)
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil || id == "" {
		return &httpError{http.StatusUnauthorized, "Wrong username or password."}
	}
	if disabled {
		return &httpError{http.StatusForbidden, "This account has been disabled."}
	}
	return a.startSession(w, r, id)
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		key := hashToken(c.Value)
		if _, err := a.db.ExecContext(r.Context(), "DELETE FROM sessions WHERE token_hash = ?", key); err != nil {
			writeError(w, r, err)
			return
		}
		a.hub.disconnect(func(c *client) bool { return c.me.key == key })
	}
	a.setCookie(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) changePassword(r *http.Request, me *session) (any, error) {
	var in struct{ Current, New string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if !a.limits.allow("password:"+me.ID, 8, 30*time.Second) {
		return nil, errRateLimited
	}
	var hash string
	if err := a.db.QueryRowContext(r.Context(), "SELECT password_hash FROM users WHERE id = ?", me.ID).Scan(&hash); err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Current)) != nil {
		return nil, badRequest("Your current password is wrong.")
	}
	return nil, a.setPassword(r.Context(), me.ID, in.New, me.key)
}

// setPassword also logs out every other session.
func (a *App) setPassword(ctx context.Context, userID, pw, keepSession string) error {
	hash, err := hashPassword(pw)
	if err != nil {
		return err
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE users SET password_hash = ? WHERE id = ?", hash, userID); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE user_id = ? AND token_hash != ?", userID, keepSession)
		return err
	})
	if err != nil {
		return err
	}
	a.hub.disconnect(func(c *client) bool { return c.me.ID == userID && c.me.key != keepSession })
	return nil
}

// ResetPassword is used by the command line for people locked out of their instance.
func ResetPassword(dataDir, username, pw string) error {
	db, err := openDB(dataDir + "/accord.db")
	if err != nil {
		return err
	}
	defer db.Close()
	hash, err := hashPassword(pw)
	if err != nil {
		return err
	}
	return inTx(context.Background(), db, func(tx *sql.Tx) error {
		var id string
		if err := tx.QueryRow("SELECT id FROM users WHERE username = ?", username).Scan(&id); err != nil {
			return badRequest("no user called " + username)
		}
		if _, err := tx.Exec("UPDATE users SET password_hash = ?, disabled = 0 WHERE id = ?", hash, id); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", id)
		return err
	})
}

// cleanText trims a field and enforces a length in characters.
func cleanText(s, what string, minLen, maxLen int) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < minLen || n > maxLen || !utf8.ValidString(s) {
		if minLen > 0 && n < minLen {
			return "", badRequest(what + " can't be empty.")
		}
		return "", badRequest(what + " is too long.")
	}
	return s, nil
}

func cleanColor(s string) (string, error) {
	s = strings.ToLower(s)
	if s != "" && !colorRE.MatchString(s) {
		return "", badRequest("Colours must look like #5865f2.")
	}
	return s, nil
}

func (a *App) updateMe(r *http.Request, me *session) (any, error) {
	var in struct {
		DisplayName *string `json:"display_name"`
		Avatar      *string `json:"avatar"`
		Banner      *string `json:"banner"`
		Bio         *string `json:"bio"`
		Color       *string `json:"color"`
		Status      *string `json:"status"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	u, status := me.User, me.Status
	var err error
	if in.DisplayName != nil {
		if u.DisplayName, err = cleanText(*in.DisplayName, "Your display name", 1, 32); err != nil {
			return nil, err
		}
	}
	if in.Bio != nil {
		if u.Bio, err = cleanText(*in.Bio, "Your bio", 0, 1000); err != nil {
			return nil, err
		}
	}
	if in.Color != nil {
		if u.Color, err = cleanColor(*in.Color); err != nil {
			return nil, err
		}
	}
	if in.Status != nil {
		if !slices.Contains(statuses, *in.Status) {
			return nil, badRequest("Unknown status.")
		}
		status = *in.Status
	}
	ctx := r.Context()
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := claimAsset(tx, me.ID, in.Avatar, &u.Avatar); err != nil {
			return err
		}
		if err := claimAsset(tx, me.ID, in.Banner, &u.Banner); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE users SET display_name=?, avatar=?, banner=?, bio=?, color=?, status=? WHERE id=?",
			u.DisplayName, u.Avatar, u.Banner, u.Bio, u.Color, status, me.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if status != me.Status {
		a.hub.setStatus(me.ID, status)
		a.broadcastPresence(ctx, me.ID)
	}
	if u != me.User {
		guilds, err := list(ctx, a.db, scanString, "SELECT guild_id FROM members WHERE user_id = ?", me.ID)
		if err != nil {
			return nil, err
		}
		for _, g := range guilds {
			a.forgetGuild(g)
		}
		ids, err := a.contacts(ctx, me.ID)
		if err != nil {
			return nil, err
		}
		a.hub.send(ids, "user_update", u)
		a.sweepSoon()
	}
	return u, nil
}
