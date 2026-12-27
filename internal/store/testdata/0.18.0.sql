-- The tables that 0.18.0 makes, with a suggestion and two rows in Plex.
CREATE TABLE plex_ids (
	rating_key TEXT PRIMARY KEY,
	tmdb       INTEGER NOT NULL,
	tvdb       INTEGER NOT NULL
);
CREATE TABLE searches (
	key TEXT PRIMARY KEY,
	at  INTEGER NOT NULL
);
CREATE TABLE against (
	key TEXT PRIMARY KEY,
	at  INTEGER NOT NULL
);
CREATE TABLE decisions (
	id      INTEGER PRIMARY KEY,
	at      INTEGER NOT NULL,
	dry_run INTEGER NOT NULL,
	action  TEXT NOT NULL,
	title   TEXT NOT NULL,
	reason  TEXT NOT NULL
, kind TEXT NOT NULL DEFAULT '');
CREATE INDEX decisions_at ON decisions (at);
CREATE TABLE search_log (
	id       INTEGER PRIMARY KEY,
	at       INTEGER NOT NULL,
	kind     TEXT NOT NULL,
	title_id INTEGER NOT NULL,
	title    TEXT NOT NULL,
	season   INTEGER NOT NULL,
	episode  INTEGER NOT NULL,
	found    INTEGER NOT NULL,
	approved INTEGER NOT NULL,
	outcome  TEXT NOT NULL,
	reason   TEXT NOT NULL
);
CREATE INDEX search_log_at ON search_log (at);
CREATE TABLE grabs (
	id           INTEGER PRIMARY KEY,
	at           INTEGER NOT NULL,
	kind         TEXT NOT NULL,
	title_id     INTEGER NOT NULL,
	title        TEXT NOT NULL,
	season       INTEGER NOT NULL,
	episode      INTEGER NOT NULL,
	release      TEXT NOT NULL,
	quality      TEXT NOT NULL,
	indexer      TEXT NOT NULL,
	seeders      INTEGER NOT NULL,
	enough_seeds INTEGER NOT NULL,
	pack         INTEGER NOT NULL
);
CREATE INDEX grabs_at ON grabs (at);
CREATE TABLE waits (
	key   TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	since INTEGER NOT NULL,
	ready INTEGER
);
CREATE TABLE swapped (
	key     TEXT NOT NULL,
	release TEXT NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY (key, release)
);
CREATE TABLE progress (
	key       TEXT PRIMARY KEY,
	remaining INTEGER NOT NULL,
	since     INTEGER NOT NULL,
	seen      INTEGER NOT NULL
);
CREATE TABLE events (
	id      INTEGER PRIMARY KEY,
	at      INTEGER NOT NULL,
	key     TEXT NOT NULL,
	what    TEXT NOT NULL,
	kind    TEXT NOT NULL,
	title   TEXT NOT NULL,
	message TEXT NOT NULL,
	tmdb    INTEGER NOT NULL,
	tvdb    INTEGER NOT NULL,
	sent    INTEGER NOT NULL DEFAULT 0,
	UNIQUE (key, what)
);
CREATE TABLE webhook (
	id      INTEGER PRIMARY KEY CHECK (id = 1),
	url     TEXT NOT NULL,
	types   INTEGER NOT NULL,
	payload TEXT NOT NULL
);
CREATE TABLE feed (
	id   INTEGER PRIMARY KEY CHECK (id = 1),
	at   INTEGER NOT NULL,
	body BLOB NOT NULL
);
CREATE TABLE feed_marks (
	kind  TEXT NOT NULL,
	id    TEXT NOT NULL,
	title TEXT NOT NULL,
	year  INTEGER NOT NULL,
	mark  TEXT NOT NULL,
	at    INTEGER NOT NULL,
	PRIMARY KEY (kind, id)
);
CREATE TABLE feed_cache (
	key  TEXT PRIMARY KEY,
	at   INTEGER NOT NULL,
	body BLOB NOT NULL
);
CREATE TABLE places (
	key     TEXT PRIMARY KEY,
	season  INTEGER NOT NULL,
	episode INTEGER NOT NULL,
	seen    INTEGER NOT NULL,
	at      INTEGER NOT NULL
);
CREATE TABLE packs (
	key  TEXT NOT NULL,
	hash TEXT NOT NULL,
	name TEXT NOT NULL,
	path TEXT NOT NULL,
	PRIMARY KEY (key, hash)
);
CREATE TABLE keeps (
	key  TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	id   INTEGER NOT NULL,
	at   INTEGER NOT NULL
);
CREATE TABLE asks (
	show    TEXT NOT NULL,
	episode INTEGER NOT NULL,
	at      INTEGER NOT NULL,
	PRIMARY KEY (show, episode)
);
CREATE TABLE replacing (
	key  TEXT PRIMARY KEY,
	swap TEXT NOT NULL
);
CREATE TABLE picks (
	kind TEXT NOT NULL,
	id   TEXT NOT NULL,
	pick TEXT NOT NULL,
	PRIMARY KEY (kind, id)
);
CREATE TABLE pick_rows (
	library    TEXT PRIMARY KEY,
	collection TEXT NOT NULL,
	title      TEXT NOT NULL,
	placed     INTEGER NOT NULL
);
INSERT INTO picks VALUES ('movie', 'a', '{"Kind":"movie","ID":"a","Title":"One","Year":2001,"Known":5,"App":9,"Root":"/films","Key":"600","At":"2027-01-15T08:00:00Z","Grabbed":"2027-01-15T08:00:00Z","Arrived":"2027-01-15T08:00:00Z","Played":"0001-01-01T00:00:00Z","Leaving":"0001-01-01T00:00:00Z","Over":"0001-01-01T00:00:00Z","Why":"","Yours":false,"Checked":"0001-01-01T00:00:00Z","Missing":"0001-01-01T00:00:00Z","Unlisted":"0001-01-01T00:00:00Z","Many":false,"Lost":"0001-01-01T00:00:00Z","Witness":0,"Hashes":null}');
INSERT INTO pick_rows VALUES ('1', '901', 'Films for you', 1), ('2', '902', 'Shows for you', 0);
