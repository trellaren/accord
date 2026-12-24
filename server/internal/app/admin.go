package app

import (
	"database/sql"
	"net/http"
)

type adminUser struct {
	User
	IsAdmin  bool  `json:"is_admin"`
	Disabled bool  `json:"disabled"`
	Storage  int64 `json:"storage"`
}

func (a *App) adminOverview(r *http.Request, me *session) (any, error) {
	if !me.IsAdmin {
		return nil, errForbidden
	}
	users, err := list(r.Context(), a.db, func(r *sql.Rows, u *adminUser) error {
		return r.Scan(append(u.User.fields(), &u.IsAdmin, &u.Disabled, &u.Storage)...)
	}, "SELECT "+userCols+`, u.is_admin, u.disabled,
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
	a.hub.broadcast("settings", s)
	return s, nil
}

func (a *App) adminUpdateUser(r *http.Request, me *session) (any, error) {
	if !me.IsAdmin {
		return nil, errForbidden
	}
	ctx, uid := r.Context(), r.PathValue("uid")
	var in struct {
		IsAdmin  *bool   `json:"is_admin"`
		Disabled *bool   `json:"disabled"`
		Password *string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if uid == me.ID {
		return nil, badRequest("Ask another admin to change your own account.") // Prevents locking everyone out.
	}
	var admin, disabled bool
	if err := a.db.QueryRowContext(ctx, "SELECT is_admin, disabled FROM users WHERE id = ?", uid).Scan(&admin, &disabled); err != nil {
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
	if in.Disabled != nil {
		disabled = *in.Disabled
	}
	if _, err := a.db.ExecContext(ctx, "UPDATE users SET is_admin = ?, disabled = ? WHERE id = ?", admin, disabled, uid); err != nil {
		return nil, err
	}
	if in.Disabled != nil || in.IsAdmin != nil {
		// Reconnecting picks up the new rights, or fails if disabled.
		a.hub.disconnect(func(c *client) bool { return c.me.ID == uid })
	}
	return nil, nil
}
