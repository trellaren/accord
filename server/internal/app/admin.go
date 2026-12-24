package app

import (
	"database/sql"
	"net/http"
)

type adminUser struct {
	User
	IsAdmin  bool  `json:"is_admin"`
	Uncapped bool  `json:"uncapped"`
	Disabled bool  `json:"disabled"`
	Storage  int64 `json:"storage"`
}

func (a *App) adminOverview(r *http.Request, me *session) (any, error) {
	if !me.IsAdmin {
		return nil, errForbidden
	}
	users, err := list(r.Context(), a.db, func(r *sql.Rows, u *adminUser) error {
		return r.Scan(append(u.User.fields(), &u.IsAdmin, &u.Uncapped, &u.Disabled, &u.Storage)...)
	}, "SELECT "+userCols+`, u.is_admin, u.uncapped, u.disabled,
		(SELECT COALESCE(SUM(size), 0) FROM files WHERE owner_id = u.id) FROM users u ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"settings": a.config(), "users": users}
	if free, ok := freeDisk(a.opts.DataDir); ok {
		out["free_disk"] = free
	}
	return out, nil
}

func (a *App) adminSettings(r *http.Request, me *session) (any, error) {
	if !me.IsAdmin {
		return nil, errForbidden
	}
	s := a.config()
	if err := readJSON(r, &s); err != nil {
		return nil, err
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	if err := a.saveSettings(r.Context(), s); err != nil {
		return nil, err
	}
	exempt, err := list(r.Context(), a.db, scanString, "SELECT id FROM users WHERE uncapped = 1")
	if err != nil {
		return nil, err
	}
	a.hub.broadcast("settings", s)
	a.hub.send(exempt, "settings", s.uncapped())
	return s, nil
}

func (a *App) adminUpdateUser(r *http.Request, me *session) (any, error) {
	if !me.IsAdmin {
		return nil, errForbidden
	}
	ctx, uid := r.Context(), r.PathValue("uid")
	var in struct {
		IsAdmin  *bool   `json:"is_admin"`
		Uncapped *bool   `json:"uncapped"`
		Disabled *bool   `json:"disabled"`
		Password *string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if uid == me.ID && (in.IsAdmin != nil || in.Disabled != nil || in.Password != nil) {
		return nil, badRequest("Ask another admin to change your own account.") // Prevents locking everyone out.
	}
	var admin, uncapped, disabled bool
	if err := a.db.QueryRowContext(ctx, "SELECT is_admin, uncapped, disabled FROM users WHERE id = ?", uid).Scan(&admin, &uncapped, &disabled); err != nil {
		return nil, err
	}
	if in.Password != nil {
		if err := a.setPassword(ctx, uid, *in.Password, ""); err != nil {
			return nil, err
		}
	}
	if in.IsAdmin != nil {
		admin = *in.IsAdmin
	}
	if in.Uncapped != nil {
		uncapped = *in.Uncapped
	}
	if in.Disabled != nil {
		disabled = *in.Disabled
	}
	if _, err := a.db.ExecContext(ctx, "UPDATE users SET is_admin = ?, uncapped = ?, disabled = ? WHERE id = ?", admin, uncapped, disabled, uid); err != nil {
		return nil, err
	}
	if in.Uncapped != nil {
		a.hub.send([]string{uid}, "settings", a.configFor(uncapped))
	}
	if in.Disabled != nil || in.IsAdmin != nil {
		// Reconnecting picks up the new rights, or fails if disabled.
		a.hub.disconnect(func(c *client) bool { return c.me.ID == uid })
	}
	return nil, nil
}
