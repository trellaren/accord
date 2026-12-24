package app

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// guildChanged reloads a guild, pushes each online member their own view of it,
// and removes people from calls they may no longer be in.
func (a *App) guildChanged(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx) // The write is committed, so always announce it.
	a.forgetGuild(id)
	g, err := a.guild(ctx, id)
	if err != nil || g == nil {
		return err
	}
	for _, m := range g.Members {
		if a.hub.connected(m.User.ID) {
			a.hub.send([]string{m.User.ID}, "guild_update", a.guildPayload(g, m.User.ID))
		}
	}
	a.recheckVoice(g)
	return nil
}

func (a *App) guildPayload(g *Guild, userID string) map[string]any {
	view := g.viewFor(userID, a.hub.visibleStatus)
	voice := map[string][]VoiceState{}
	for _, c := range view.Channels {
		if c.Type == "voice" {
			voice[c.ID] = a.hub.voiceStates(c.ID)
		}
	}
	return map[string]any{"guild": view, "voice": voice}
}

func (a *App) createGuild(r *http.Request, me *session) (any, error) {
	var in struct {
		Name string  `json:"name"`
		Icon *string `json:"icon"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	name, err := cleanText(in.Name, "The server name", 1, 100)
	if err != nil {
		return nil, err
	}
	id, textCat, voiceCat, text := newID(), newID(), newID(), newID()
	err = inTx(r.Context(), a.db, func(tx *sql.Tx) error {
		var icon string
		if err := claimAsset(tx, me.ID, in.Icon, &icon); err != nil {
			return err
		}
		for _, s := range []struct {
			q    string
			args []any
		}{
			{"INSERT INTO guilds (id, name, icon, owner_id) VALUES (?, ?, ?, ?)", []any{id, name, icon, me.ID}},
			{"INSERT INTO members (guild_id, user_id) VALUES (?, ?)", []any{id, me.ID}},
			{"INSERT INTO roles (id, guild_id, name, position, permissions) VALUES (?, ?, 'everyone', 0, ?)", []any{id, id, permDefault}},
			{"INSERT INTO channels (id, guild_id, type, name, position) VALUES (?, ?, 'category', 'Text channels', 0)", []any{textCat, id}},
			{"INSERT INTO channels (id, guild_id, type, name, position, parent_id) VALUES (?, ?, 'text', 'general', 1, ?)", []any{text, id, textCat}},
			{"INSERT INTO channels (id, guild_id, type, name, position) VALUES (?, ?, 'category', 'Voice channels', 2)", []any{voiceCat, id}},
			{"INSERT INTO channels (id, guild_id, type, name, position, parent_id) VALUES (?, ?, 'voice', 'General', 3, ?)", []any{newID(), id, voiceCat}},
		} {
			if _, err := tx.Exec(s.q, s.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, a.guildChanged(r.Context(), id)
}

func (a *App) updateGuild(r *http.Request, me *session) (any, error) {
	ctx, id := r.Context(), r.PathValue("gid")
	g, err := a.guildAccess(ctx, me.ID, id, PermManageGuild)
	if err != nil {
		return nil, err
	}
	var in struct {
		Name    *string `json:"name"`
		Icon    *string `json:"icon"`
		Banner  *string `json:"banner"`
		OwnerID *string `json:"owner_id"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	name, icon, banner, owner := g.Name, g.Icon, g.Banner, g.OwnerID
	if in.Name != nil {
		if name, err = cleanText(*in.Name, "The server name", 1, 100); err != nil {
			return nil, err
		}
	}
	if in.OwnerID != nil && *in.OwnerID != owner {
		if owner != me.ID {
			return nil, errForbidden
		}
		if g.member(*in.OwnerID) == nil {
			return nil, badRequest("The new owner must be a member.")
		}
		owner = *in.OwnerID
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := claimAsset(tx, me.ID, in.Icon, &icon); err != nil {
			return err
		}
		if err := claimAsset(tx, me.ID, in.Banner, &banner); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE guilds SET name=?, icon=?, banner=?, owner_id=? WHERE id=?", name, icon, banner, owner, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	a.sweepSoon()
	return nil, a.guildChanged(ctx, id)
}

func (a *App) deleteGuild(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), 0)
	if err != nil {
		return nil, err
	}
	if g.OwnerID != me.ID {
		return nil, errForbidden
	}
	if _, err := a.db.ExecContext(r.Context(), "DELETE FROM guilds WHERE id = ?", g.ID); err != nil {
		return nil, err
	}
	a.forgetGuild(g.ID)
	var ids []string
	for _, m := range g.Members {
		ids = append(ids, m.User.ID)
	}
	for _, c := range g.Channels {
		a.closeCall(c.ID)
	}
	a.hub.send(ids, "guild_delete", map[string]string{"id": g.ID})
	a.sweepSoon()
	return nil, nil
}

// ---- Members ----

func (a *App) removeMember(ctx context.Context, g *Guild, userID string) error {
	if _, err := a.db.ExecContext(ctx, "DELETE FROM members WHERE guild_id = ? AND user_id = ?", g.ID, userID); err != nil {
		return err
	}
	a.hub.send([]string{userID}, "guild_delete", map[string]string{"id": g.ID})
	return a.guildChanged(ctx, g.ID)
}

func (a *App) leaveGuild(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), 0)
	if err != nil {
		return nil, err
	}
	if g.OwnerID == me.ID {
		return nil, badRequest("Transfer ownership or delete the server instead.")
	}
	return nil, a.removeMember(r.Context(), g, me.ID)
}

func (a *App) kickMember(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermKick)
	if err != nil {
		return nil, err
	}
	uid := r.PathValue("uid")
	if g.member(uid) == nil {
		return nil, errNotFound
	}
	if g.topRole(uid) >= g.topRole(me.ID) {
		return nil, errForbidden
	}
	return nil, a.removeMember(r.Context(), g, uid)
}

func (a *App) updateMember(r *http.Request, me *session) (any, error) {
	ctx, uid := r.Context(), r.PathValue("uid")
	g, err := a.guildAccess(ctx, me.ID, r.PathValue("gid"), 0)
	if err != nil {
		return nil, err
	}
	m := g.member(uid)
	if m == nil {
		return nil, errNotFound
	}
	var in struct {
		Nick  *string   `json:"nick"`
		Roles *[]string `json:"roles"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	mine := g.perms(me.ID, nil)
	nick := m.Nick
	if in.Nick != nil {
		if uid != me.ID && (!mine.has(PermManageGuild) || g.topRole(uid) >= g.topRole(me.ID)) {
			return nil, errForbidden
		}
		if nick, err = cleanText(*in.Nick, "The nickname", 0, 32); err != nil {
			return nil, err
		}
	}
	roles := m.Roles
	if in.Roles != nil {
		roles = *in.Roles
		slices.Sort(roles)
		roles = slices.Compact(roles)
		if !mine.has(PermManageRoles) {
			return nil, errForbidden
		}
		// Only roles that actually change need to be below the caller's own.
		for _, role := range g.Roles {
			if slices.Contains(roles, role.ID) != slices.Contains(m.Roles, role.ID) && role.Position >= g.topRole(me.ID) {
				return nil, errForbidden
			}
		}
		for _, id := range roles {
			if g.roleByID[id] == nil || id == g.ID {
				return nil, badRequest("Unknown role.")
			}
		}
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE members SET nick = ? WHERE guild_id = ? AND user_id = ?", nick, g.ID, uid); err != nil {
			return err
		}
		if in.Roles == nil {
			return nil
		}
		if _, err := tx.Exec("DELETE FROM member_roles WHERE guild_id = ? AND user_id = ?", g.ID, uid); err != nil {
			return err
		}
		for _, id := range roles {
			if _, err := tx.Exec("INSERT INTO member_roles (guild_id, user_id, role_id) VALUES (?, ?, ?)", g.ID, uid, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return nil, a.guildChanged(ctx, g.ID)
}

type ban struct {
	User   User   `json:"user"`
	Reason string `json:"reason"`
}

func (a *App) listBans(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermBan)
	if err != nil {
		return nil, err
	}
	return list(r.Context(), a.db, func(r *sql.Rows, b *ban) error { return r.Scan(append(b.User.fields(), &b.Reason)...) },
		"SELECT "+userCols+", b.reason FROM bans b JOIN users u ON u.id = b.user_id WHERE b.guild_id = ? ORDER BY u.username", g.ID)
}

func (a *App) banMember(r *http.Request, me *session) (any, error) {
	ctx, uid := r.Context(), r.PathValue("uid")
	g, err := a.guildAccess(ctx, me.ID, r.PathValue("gid"), PermBan)
	if err != nil {
		return nil, err
	}
	if g.member(uid) == nil {
		return nil, errNotFound
	}
	if g.topRole(uid) >= g.topRole(me.ID) {
		return nil, errForbidden
	}
	var in struct{ Reason string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	reason, err := cleanText(in.Reason, "The reason", 0, 500)
	if err != nil {
		return nil, err
	}
	if _, err := a.db.ExecContext(ctx, "INSERT OR REPLACE INTO bans (guild_id, user_id, reason) VALUES (?, ?, ?)", g.ID, uid, reason); err != nil {
		return nil, err
	}
	return nil, a.removeMember(ctx, g, uid)
}

func (a *App) unbanMember(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermBan)
	if err != nil {
		return nil, err
	}
	_, err = a.db.ExecContext(r.Context(), "DELETE FROM bans WHERE guild_id = ? AND user_id = ?", g.ID, r.PathValue("uid"))
	return nil, err
}

// ---- Roles ----

type roleInput struct {
	Name        *string `json:"name"`
	Color       *string `json:"color"`
	Permissions *Perm   `json:"permissions"`
}

// apply validates changes. Nobody can grant or revoke a permission they lack.
func (in roleInput) apply(role *Role, mine Perm) (err error) {
	if in.Name != nil {
		if role.Name, err = cleanText(*in.Name, "The role name", 1, 50); err != nil {
			return err
		}
	}
	if in.Color != nil {
		if role.Color, err = cleanColor(*in.Color); err != nil {
			return err
		}
	}
	if in.Permissions != nil {
		p := *in.Permissions & permAll
		if !mine.has(p ^ role.Permissions) {
			return errForbidden
		}
		role.Permissions = p
	}
	return nil
}

func (a *App) createRole(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	g, err := a.guildAccess(ctx, me.ID, r.PathValue("gid"), PermManageRoles)
	if err != nil {
		return nil, err
	}
	if g.topRole(me.ID) == 0 {
		return nil, errForbidden
	}
	if len(g.Roles) >= 250 {
		return nil, badRequest("This server has too many roles.")
	}
	var in roleInput
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	role := Role{ID: newID(), Name: "new role"}
	if err := in.apply(&role, g.perms(me.ID, nil)); err != nil {
		return nil, err
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE roles SET position = position + 1 WHERE guild_id = ? AND position > 0", g.ID); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO roles (id, guild_id, name, color, position, permissions) VALUES (?, ?, ?, ?, 1, ?)",
			role.ID, g.ID, role.Name, role.Color, role.Permissions)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": role.ID}, a.guildChanged(ctx, g.ID)
}

func (a *App) editableRole(r *http.Request, me *session) (*Guild, *Role, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermManageRoles)
	if err != nil {
		return nil, nil, err
	}
	role := g.roleByID[r.PathValue("rid")]
	if role == nil {
		return nil, nil, errNotFound
	}
	if role.Position >= g.topRole(me.ID) {
		return nil, nil, errForbidden
	}
	cp := *role
	return g, &cp, nil
}

func (a *App) updateRole(r *http.Request, me *session) (any, error) {
	g, role, err := a.editableRole(r, me)
	if err != nil {
		return nil, err
	}
	var in roleInput
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if role.ID == g.ID {
		in.Name, in.Color = nil, nil
	}
	if err := in.apply(role, g.perms(me.ID, nil)); err != nil {
		return nil, err
	}
	if _, err := a.db.ExecContext(r.Context(), "UPDATE roles SET name = ?, color = ?, permissions = ? WHERE id = ?",
		role.Name, role.Color, role.Permissions, role.ID); err != nil {
		return nil, err
	}
	return nil, a.guildChanged(r.Context(), g.ID)
}

func (a *App) deleteRole(r *http.Request, me *session) (any, error) {
	g, role, err := a.editableRole(r, me)
	if err != nil {
		return nil, err
	}
	if role.ID == g.ID {
		return nil, badRequest("The everyone role can't be deleted.")
	}
	err = inTx(r.Context(), a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM roles WHERE id = ?", role.ID); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE roles SET position = position - 1 WHERE guild_id = ? AND position > ?", g.ID, role.Position)
		return err
	})
	if err != nil {
		return nil, err
	}
	return nil, a.guildChanged(r.Context(), g.ID)
}

// arrangeRoles takes every role id except everyone, highest first.
func (a *App) arrangeRoles(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermManageRoles)
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := readJSON(r, &ids); err != nil {
		return nil, err
	}
	if len(ids) != len(g.Roles)-1 {
		return nil, badRequest("The role list changed. Try again.")
	}
	position := map[string]int{}
	for i, id := range ids {
		role := g.roleByID[id]
		if role == nil || id == g.ID || position[id] != 0 {
			return nil, badRequest("The role list changed. Try again.")
		}
		position[id] = len(ids) - i
		if top := g.topRole(me.ID); role.Position != position[id] && (role.Position >= top || position[id] >= top) {
			return nil, errForbidden
		}
	}
	err = inTx(r.Context(), a.db, func(tx *sql.Tx) error {
		for id, p := range position {
			if _, err := tx.Exec("UPDATE roles SET position = ? WHERE id = ?", p, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return nil, a.guildChanged(r.Context(), g.ID)
}

// ---- Channels ----

type channelInput struct {
	Type      string  `json:"type"`
	Name      *string `json:"name"`
	Topic     *string `json:"topic"`
	ParentID  *string `json:"parent_id"`
	Bitrate   *int    `json:"bitrate"`
	UserLimit *int    `json:"user_limit"`
	Private   bool    `json:"private"`
}

func (in channelInput) apply(g *Guild, c *Channel) (err error) {
	if in.Name != nil {
		if c.Name, err = cleanText(*in.Name, "The channel name", 1, 100); err != nil {
			return err
		}
	}
	if in.Topic != nil {
		if c.Topic, err = cleanText(*in.Topic, "The topic", 0, 1024); err != nil {
			return err
		}
	}
	if in.ParentID != nil {
		if p := g.channel(*in.ParentID); *in.ParentID != "" && (p == nil || p.Type != "category" || c.Type == "category") {
			return badRequest("Unknown category.")
		}
		c.ParentID = *in.ParentID
	}
	if in.Bitrate != nil {
		// 510 kbps is the most Opus supports. No boosts required.
		if *in.Bitrate < 8000 || *in.Bitrate > 510_000 {
			return badRequest("The audio bitrate must be 8 to 510 kbps.")
		}
		c.Bitrate = *in.Bitrate
	}
	if in.UserLimit != nil {
		if *in.UserLimit < 0 || *in.UserLimit > 99 {
			return badRequest("The user limit must be 0 to 99.")
		}
		c.UserLimit = *in.UserLimit
	}
	return nil
}

func (a *App) createChannel(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	g, err := a.guildAccess(ctx, me.ID, r.PathValue("gid"), PermManageChannels)
	if err != nil {
		return nil, err
	}
	var in channelInput
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if in.Type != "text" && in.Type != "voice" && in.Type != "category" {
		return nil, badRequest("Unknown channel type.")
	}
	if in.Name == nil {
		return nil, badRequest("The channel name can't be empty.")
	}
	if len(g.Channels) >= 500 {
		return nil, badRequest("This server has too many channels.")
	}
	c := Channel{ID: newID(), Type: in.Type, Bitrate: 128_000}
	if err := in.apply(g, &c); err != nil {
		return nil, err
	}
	// A private channel must stay visible to the person creating it.
	keep := ""
	if in.Private && !g.perms(me.ID, nil).has(PermAdmin) {
		for _, role := range g.Roles { // Highest first.
			if slices.Contains(g.member(me.ID).Roles, role.ID) {
				keep = role.ID
				break
			}
		}
		if keep == "" {
			return nil, badRequest("You need a role before you can create a private channel.")
		}
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO channels (id, guild_id, type, name, topic, parent_id, bitrate, user_limit, position)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM channels WHERE guild_id = ?))`,
			c.ID, g.ID, c.Type, c.Name, c.Topic, c.ParentID, c.Bitrate, c.UserLimit, g.ID); err != nil {
			return err
		}
		if !in.Private {
			return nil
		}
		if _, err := tx.Exec("INSERT INTO overwrites (channel_id, role_id, allow, deny) VALUES (?, ?, 0, ?)", c.ID, g.ID, PermView); err != nil {
			return err
		}
		if keep != "" {
			_, err := tx.Exec("INSERT INTO overwrites (channel_id, role_id, allow, deny) VALUES (?, ?, ?, 0)", c.ID, keep, PermView)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": c.ID}, a.guildChanged(ctx, g.ID)
}

// guildChannel resolves a guild channel (never a DM) the user may manage.
func (a *App) guildChannel(ctx context.Context, userID, channelID string, need Perm) (*access, error) {
	ac, err := a.access(ctx, userID, channelID, need)
	if err == nil && ac.guild == nil {
		return nil, errForbidden
	}
	return ac, err
}

func (a *App) updateChannel(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	ac, err := a.guildChannel(ctx, me.ID, r.PathValue("cid"), PermManageChannels)
	if err != nil {
		return nil, err
	}
	var in channelInput
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	c := *ac.channel
	if err := in.apply(ac.guild, &c); err != nil {
		return nil, err
	}
	if _, err := a.db.ExecContext(ctx, "UPDATE channels SET name=?, topic=?, parent_id=?, bitrate=?, user_limit=? WHERE id=?",
		c.Name, c.Topic, c.ParentID, c.Bitrate, c.UserLimit, c.ID); err != nil {
		return nil, err
	}
	return nil, a.guildChanged(ctx, ac.guild.ID)
}

func (a *App) deleteChannel(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	ac, err := a.guildChannel(ctx, me.ID, r.PathValue("cid"), PermManageChannels)
	if err != nil {
		return nil, err
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE channels SET parent_id = '' WHERE parent_id = ?", ac.channel.ID); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM channels WHERE id = ?", ac.channel.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	a.closeCall(ac.channel.ID)
	a.sweepSoon()
	return nil, a.guildChanged(ctx, ac.guild.ID)
}

// arrangeChannels sets the order and category of the listed channels.
func (a *App) arrangeChannels(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermManageChannels)
	if err != nil {
		return nil, err
	}
	var in []struct {
		ID       string `json:"id"`
		ParentID string `json:"parent_id"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	for _, e := range in {
		c, p := g.channel(e.ID), g.channel(e.ParentID)
		if c == nil || e.ParentID != "" && (p == nil || p.Type != "category" || c.Type == "category") {
			return nil, badRequest("The channel list changed. Try again.")
		}
	}
	err = inTx(r.Context(), a.db, func(tx *sql.Tx) error {
		for i, e := range in {
			if _, err := tx.Exec("UPDATE channels SET position = ?, parent_id = ? WHERE id = ?", i, e.ParentID, e.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return nil, a.guildChanged(r.Context(), g.ID)
}

// Permissions that make sense for a single channel.
const permChannel = PermView | PermSend | PermAttach | PermReact | PermMentionEveryone | PermManageMessages | PermConnect | PermSpeak | PermVideo

func (a *App) setOverwrite(r *http.Request, me *session) (any, error) {
	ctx := r.Context()
	ac, err := a.guildChannel(ctx, me.ID, r.PathValue("cid"), PermManageChannels)
	if err != nil {
		return nil, err
	}
	g, rid := ac.guild, r.PathValue("rid")
	role := g.roleByID[rid]
	if role == nil {
		return nil, errNotFound
	}
	var in, old Overwrite
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	in.Allow &= permChannel
	in.Deny &= permChannel &^ in.Allow
	for _, o := range ac.channel.Overwrites {
		if o.RoleID == rid {
			old = o
		}
	}
	if rid != g.ID && role.Position >= g.topRole(me.ID) || !ac.perms.has((in.Allow^old.Allow)|(in.Deny^old.Deny)) {
		return nil, errForbidden
	}
	if in.Allow|in.Deny == 0 {
		_, err = a.db.ExecContext(ctx, "DELETE FROM overwrites WHERE channel_id = ? AND role_id = ?", ac.channel.ID, rid)
	} else {
		_, err = a.db.ExecContext(ctx, "INSERT OR REPLACE INTO overwrites (channel_id, role_id, allow, deny) VALUES (?, ?, ?, ?)",
			ac.channel.ID, rid, in.Allow, in.Deny)
	}
	if err != nil {
		return nil, err
	}
	return nil, a.guildChanged(ctx, g.ID)
}

// ---- Emoji ----

var emojiNameRE = regexp.MustCompile(`^[A-Za-z0-9_]{2,32}$`)

func (a *App) createEmoji(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermManageEmoji)
	if err != nil {
		return nil, err
	}
	var in struct{ Name, File string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if !emojiNameRE.MatchString(in.Name) {
		return nil, badRequest("Emoji names are 2 to 32 letters, numbers or underscores.")
	}
	if in.File == "" {
		return nil, badRequest("Choose an image.")
	}
	err = inTx(r.Context(), a.db, func(tx *sql.Tx) error {
		var id string
		if err := claimAsset(tx, me.ID, &in.File, &id); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO emojis (id, guild_id, name) VALUES (?, ?, ?)", id, g.ID, in.Name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return nil, a.guildChanged(r.Context(), g.ID)
}

func (a *App) deleteEmoji(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermManageEmoji)
	if err != nil {
		return nil, err
	}
	if _, err := a.db.ExecContext(r.Context(), "DELETE FROM emojis WHERE id = ? AND guild_id = ?", r.PathValue("eid"), g.ID); err != nil {
		return nil, err
	}
	a.sweepSoon()
	return nil, a.guildChanged(r.Context(), g.ID)
}

// ---- Invites ----

type Invite struct {
	Code      string `json:"code"`
	CreatorID string `json:"creator_id"`
	ExpiresAt int64  `json:"expires_at"`
	MaxUses   int    `json:"max_uses"`
	Uses      int    `json:"uses"`
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// usableInvite returns the guild an unexpired invite leads to.
func usableInvite(ctx context.Context, db rowQuerier, code string) (guildID string, err error) {
	err = db.QueryRowContext(ctx, `SELECT guild_id FROM invites WHERE code = ?
		AND (expires_at = 0 OR expires_at > ?) AND (max_uses = 0 OR uses < max_uses)`,
		strings.ToLower(code), time.Now().Unix()).Scan(&guildID)
	if err == sql.ErrNoRows {
		err = &httpError{http.StatusNotFound, "This invite is invalid or has expired."}
	}
	return
}

func (a *App) listInvites(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermManageGuild)
	if err != nil {
		return nil, err
	}
	return list(r.Context(), a.db, func(r *sql.Rows, i *Invite) error {
		return r.Scan(&i.Code, &i.CreatorID, &i.ExpiresAt, &i.MaxUses, &i.Uses)
	}, `SELECT code, creator_id, expires_at, max_uses, uses FROM invites
		WHERE guild_id = ? AND (expires_at = 0 OR expires_at > ?) ORDER BY rowid DESC`, g.ID, time.Now().Unix())
}

func (a *App) createInvite(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermInvite)
	if err != nil {
		return nil, err
	}
	var in struct {
		ExpiresIn int64 `json:"expires_in"` // Seconds, 0 = never.
		MaxUses   int   `json:"max_uses"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if in.ExpiresIn < 0 || in.MaxUses < 0 {
		return nil, badRequest("Invalid invite options.")
	}
	inv := Invite{Code: randomToken(7)[:10], CreatorID: me.ID, MaxUses: in.MaxUses}
	if in.ExpiresIn > 0 {
		inv.ExpiresAt = time.Now().Unix() + in.ExpiresIn
	}
	_, err = a.db.ExecContext(r.Context(), "INSERT INTO invites (code, guild_id, creator_id, expires_at, max_uses) VALUES (?, ?, ?, ?, ?)",
		inv.Code, g.ID, me.ID, inv.ExpiresAt, inv.MaxUses)
	return inv, err
}

func (a *App) deleteInvite(r *http.Request, me *session) (any, error) {
	g, err := a.guildAccess(r.Context(), me.ID, r.PathValue("gid"), PermManageGuild)
	if err != nil {
		return nil, err
	}
	_, err = a.db.ExecContext(r.Context(), "DELETE FROM invites WHERE code = ? AND guild_id = ?", r.PathValue("code"), g.ID)
	return nil, err
}

// handleInvitePreview needs no login: people see it before creating an account.
func (a *App) handleInvitePreview(w http.ResponseWriter, r *http.Request) {
	if !a.limits.allow("invite:"+a.clientIP(r), 30, 2*time.Second) {
		writeError(w, r, errRateLimited)
		return
	}
	id, err := usableInvite(r.Context(), a.db, r.PathValue("code"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	g, err := a.guild(r.Context(), id)
	if err == nil && g == nil {
		err = errNotFound
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"guild_id": g.ID, "name": g.Name, "members": len(g.Members)})
}

func (a *App) joinGuild(r *http.Request, me *session) (any, error) {
	ctx, code := r.Context(), strings.ToLower(r.PathValue("code"))
	if !a.limits.allow("join:"+me.ID, 20, 5*time.Second) {
		return nil, errRateLimited
	}
	var id string
	err := inTx(ctx, a.db, func(tx *sql.Tx) (err error) {
		if id, err = usableInvite(ctx, tx, code); err != nil {
			return err
		}
		var banned bool
		if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM bans WHERE guild_id = ? AND user_id = ?)", id, me.ID).Scan(&banned); err != nil {
			return err
		}
		if banned {
			return &httpError{http.StatusForbidden, "You're banned from this server."}
		}
		res, err := tx.Exec("INSERT OR IGNORE INTO members (guild_id, user_id) VALUES (?, ?)", id, me.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil // Already a member; don't use up the invite.
		}
		// History from before they joined shouldn't show up as unread.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO read_states (user_id, channel_id, last_read_id)
			SELECT ?, id, last_message_id FROM channels WHERE guild_id = ?`, me.ID, id); err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE invites SET uses = uses + 1 WHERE code = ?", code)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, a.guildChanged(ctx, id)
}
