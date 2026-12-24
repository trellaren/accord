package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite"
)

// migrations run in order, once each. Append new entries; never edit old ones.
var migrations = []string{`
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE users (
	id TEXT PRIMARY KEY,
	username TEXT NOT NULL UNIQUE COLLATE NOCASE,
	display_name TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	avatar TEXT NOT NULL DEFAULT '',
	banner TEXT NOT NULL DEFAULT '',
	bio TEXT NOT NULL DEFAULT '',
	color TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'online',
	is_admin INTEGER NOT NULL DEFAULT 0,
	disabled INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE TABLE guilds (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	icon TEXT NOT NULL DEFAULT '',
	banner TEXT NOT NULL DEFAULT '',
	owner_id TEXT NOT NULL REFERENCES users(id)
);
CREATE TABLE members (
	guild_id TEXT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	nick TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (guild_id, user_id)
);
CREATE INDEX members_user ON members(user_id);
CREATE TABLE bans (
	guild_id TEXT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	reason TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (guild_id, user_id)
);
CREATE TABLE roles (
	id TEXT PRIMARY KEY,
	guild_id TEXT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	color TEXT NOT NULL DEFAULT '',
	position INTEGER NOT NULL,
	permissions INTEGER NOT NULL
);
CREATE INDEX roles_guild ON roles(guild_id);
CREATE TABLE member_roles (
	guild_id TEXT NOT NULL,
	user_id TEXT NOT NULL,
	role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
	PRIMARY KEY (guild_id, user_id, role_id),
	FOREIGN KEY (guild_id, user_id) REFERENCES members(guild_id, user_id) ON DELETE CASCADE
);
CREATE TABLE channels (
	id TEXT PRIMARY KEY,
	guild_id TEXT REFERENCES guilds(id) ON DELETE CASCADE,
	type TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	topic TEXT NOT NULL DEFAULT '',
	parent_id TEXT NOT NULL DEFAULT '',
	position INTEGER NOT NULL DEFAULT 0,
	bitrate INTEGER NOT NULL DEFAULT 128000,
	user_limit INTEGER NOT NULL DEFAULT 0,
	last_message_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX channels_guild ON channels(guild_id);
CREATE TABLE overwrites (
	channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
	allow INTEGER NOT NULL,
	deny INTEGER NOT NULL,
	PRIMARY KEY (channel_id, role_id)
);
CREATE TABLE dm_members (
	channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (channel_id, user_id)
);
CREATE INDEX dm_members_user ON dm_members(user_id);
CREATE TABLE invites (
	code TEXT PRIMARY KEY,
	guild_id TEXT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
	creator_id TEXT NOT NULL,
	expires_at INTEGER NOT NULL DEFAULT 0,
	max_uses INTEGER NOT NULL DEFAULT 0,
	uses INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE messages (
	rid INTEGER PRIMARY KEY,
	id TEXT NOT NULL UNIQUE,
	channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	author_id TEXT NOT NULL REFERENCES users(id),
	content TEXT NOT NULL,
	reply_to TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	edited_at INTEGER NOT NULL DEFAULT 0,
	pinned INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX messages_channel ON messages(channel_id, id);
CREATE INDEX messages_pinned ON messages(channel_id, id) WHERE pinned = 1;
CREATE VIRTUAL TABLE messages_fts USING fts5(content, content='messages', content_rowid='rid');
CREATE TRIGGER messages_fts_insert AFTER INSERT ON messages BEGIN
	INSERT INTO messages_fts(rowid, content) VALUES (new.rid, new.content);
END;
CREATE TRIGGER messages_fts_delete AFTER DELETE ON messages BEGIN
	INSERT INTO messages_fts(messages_fts, rowid, content) VALUES ('delete', old.rid, old.content);
END;
CREATE TRIGGER messages_fts_update AFTER UPDATE OF content ON messages BEGIN
	INSERT INTO messages_fts(messages_fts, rowid, content) VALUES ('delete', old.rid, old.content);
	INSERT INTO messages_fts(rowid, content) VALUES (new.rid, new.content);
END;
CREATE TABLE reactions (
	message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	emoji TEXT NOT NULL,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (message_id, emoji, user_id)
);
CREATE TABLE emojis (
	id TEXT PRIMARY KEY,
	guild_id TEXT NOT NULL REFERENCES guilds(id) ON DELETE CASCADE,
	name TEXT NOT NULL
);
CREATE TABLE read_states (
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	last_read_id TEXT NOT NULL DEFAULT '',
	mentions INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, channel_id)
);
-- state: 'uploading' -> 'ready' -> 'attached' (on a message) or 'asset' (avatar, icon, emoji).
-- message_id has no foreign key so that a deleted message leaves a row for the
-- sweeper to find, and the file on disk is never leaked.
CREATE TABLE files (
	id TEXT PRIMARY KEY,
	owner_id TEXT NOT NULL,
	name TEXT NOT NULL,
	size INTEGER NOT NULL,
	received INTEGER NOT NULL DEFAULT 0,
	mime TEXT NOT NULL DEFAULT '',
	width INTEGER NOT NULL DEFAULT 0,
	height INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL,
	message_id TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX files_message ON files(message_id) WHERE message_id != '';
CREATE INDEX files_owner ON files(owner_id);
`,
	`ALTER TABLE users ADD COLUMN uncapped INTEGER NOT NULL DEFAULT 0`,
}

func openDB(path string) (*sql.DB, error) {
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(1)", "busy_timeout(5000)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	if version > len(migrations) {
		db.Close()
		return nil, fmt.Errorf("database was created by a newer version of Accord (schema %d, this build knows %d)", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		err := inTx(context.Background(), db, func(tx *sql.Tx) error {
			if _, err := tx.Exec(migrations[i]); err != nil {
				return err
			}
			_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1))
			return err
		})
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	return db, nil
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

// list runs a query and scans every row. It always returns a non-nil slice so
// JSON output is [] rather than null.
func list[T any](ctx context.Context, db querier, scan func(*sql.Rows, *T) error, q string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var v T
		if err := scan(rows, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func scanString(r *sql.Rows, s *string) error { return r.Scan(s) }

// placeholders returns "?,?,?" and the ids as query arguments.
func placeholders(ids []string) (string, []any) {
	args := make([]any, len(ids))
	b := make([]byte, 0, len(ids)*2)
	for i, id := range ids {
		args[i] = id
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b), args
}
