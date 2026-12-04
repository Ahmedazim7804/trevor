CREATE TABLE devices (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    token_hash BLOB UNIQUE,
    created_at INTEGER NOT NULL,
    last_seen INTEGER,
    ext_version TEXT
);

CREATE TABLE visits (
    id INTEGER PRIMARY KEY,
    device_id INTEGER NOT NULL REFERENCES devices(id),
    url TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    visited_at INTEGER NOT NULL,
    UNIQUE (url, visited_at)
);

CREATE INDEX visits_time ON visits(visited_at DESC, id DESC);
CREATE INDEX visits_device ON visits(device_id);

CREATE VIRTUAL TABLE visits_fts USING fts5(url, title, content='visits', content_rowid='id', tokenize='trigram');

CREATE TRIGGER visits_ai AFTER INSERT ON visits BEGIN
    INSERT INTO visits_fts(rowid, url, title) VALUES (new.id, new.url, new.title);
END;

CREATE TRIGGER visits_ad AFTER DELETE ON visits BEGIN
    INSERT INTO visits_fts(visits_fts, rowid, url, title) VALUES ('delete', old.id, old.url, old.title);
END;

CREATE TRIGGER visits_au AFTER UPDATE ON visits BEGIN
    INSERT INTO visits_fts(visits_fts, rowid, url, title) VALUES ('delete', old.id, old.url, old.title);
    INSERT INTO visits_fts(rowid, url, title) VALUES (new.id, new.url, new.title);
END;
