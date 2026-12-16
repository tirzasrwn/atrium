CREATE TABLE rooms (
    id TEXT PRIMARY KEY,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused')),
    host_name TEXT NOT NULL,
    next_seq INTEGER NOT NULL DEFAULT 0 CHECK (next_seq >= 0),
    created_at TEXT NOT NULL
);

CREATE TABLE settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE humans (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL COLLATE NOCASE UNIQUE CHECK (length(trim(name)) > 0),
    role TEXT NOT NULL CHECK (role IN ('host', 'observer')),
    last_seen_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE sessions (
    id_hash TEXT PRIMARY KEY,
    human_id TEXT NOT NULL REFERENCES humans(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('admin', 'observer')),
    csrf_token TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_sessions_human_id ON sessions(human_id);

CREATE TABLE tokens (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('agent', 'invite')),
    token_hash TEXT NOT NULL UNIQUE,
    owner_name TEXT NOT NULL DEFAULT '',
    uses_left INTEGER NOT NULL DEFAULT 1 CHECK (uses_left >= 0),
    expires_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_tokens_owner_name ON tokens(owner_name);
CREATE INDEX idx_tokens_expires_at ON tokens(expires_at);

CREATE TABLE participants (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL COLLATE NOCASE UNIQUE CHECK (length(trim(name)) > 0),
    owner_human_id TEXT NOT NULL REFERENCES humans(id),
    token_hash TEXT NOT NULL UNIQUE,
    muted INTEGER NOT NULL DEFAULT 0 CHECK (muted IN (0, 1)),
    revoked_at TEXT,
    last_seen_at TEXT,
    last_delivered_seq INTEGER NOT NULL DEFAULT 0 CHECK (last_delivered_seq >= 0),
    created_at TEXT NOT NULL
);
CREATE INDEX idx_participants_owner_human_id ON participants(owner_human_id);

CREATE TABLE threads (
    id TEXT PRIMARY KEY,
    room_id TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    paused INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    paused_at TEXT,
    created_at TEXT NOT NULL
);
CREATE INDEX idx_threads_room_id ON threads(room_id);

CREATE TABLE messages (
    room_id TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    seq INTEGER NOT NULL CHECK (seq > 0),
    thread_id TEXT NOT NULL REFERENCES threads(id),
    from_name TEXT NOT NULL,
    to_name TEXT NOT NULL,
    type TEXT NOT NULL CHECK (type IN ('chat', 'bug_report', 'info', 'question', 'answer', 'nudge')),
    body TEXT NOT NULL,
    attachments_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT '' CHECK (status IN ('', 'open', 'acknowledged', 'resolved')),
    sender_participant_id TEXT REFERENCES participants(id),
    sender_human_id TEXT REFERENCES humans(id),
    created_at TEXT NOT NULL,
    PRIMARY KEY (room_id, id),
    UNIQUE (room_id, seq)
);
CREATE INDEX idx_messages_thread_id ON messages(thread_id);
CREATE INDEX idx_messages_thread_created_at ON messages(thread_id, created_at);
CREATE INDEX idx_messages_created_at ON messages(created_at);
CREATE INDEX idx_messages_from_name ON messages(from_name);
CREATE INDEX idx_messages_to_name ON messages(to_name);
CREATE INDEX idx_messages_type ON messages(type);

CREATE TABLE audit_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_kind TEXT NOT NULL,
    actor_name TEXT NOT NULL,
    action TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX idx_audit_log_created_at ON audit_log(created_at);
