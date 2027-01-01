// Package store keeps history, events and settings in SQLite.
package store

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

type Point struct {
	TS   int64    `json:"ts"`
	CPU  *float64 `json:"cpu"`
	Mem  *float64 `json:"mem"`
	Disk *float64 `json:"disk"`
	RX   *float64 `json:"rx"`
	TX   *float64 `json:"tx"`
}

type EventKind string

const (
	Action   EventKind = "action"
	Alert    EventKind = "alert"
	Recovery EventKind = "recovery"
	Auth     EventKind = "auth"
)

type Event struct {
	ID      int64     `json:"id"`
	TS      int64     `json:"ts"`
	Kind    EventKind `json:"kind"`
	Message string    `json:"message"`
	Person  string    `json:"person"` // who did it, by the name at that time; "" for what happened by itself
	OK      bool      `json:"ok"`
}

type Settings struct {
	CPUPercent     int      `json:"cpuPercent"`
	MemPercent     int      `json:"memPercent"`
	DiskPercent    int      `json:"diskPercent"`
	SustainMinutes int      `json:"sustainMinutes"`
	TelegramChatID string   `json:"telegramChatId"`
	Sites          []string `json:"sites"`
}

const (
	keySettings      = "settings"
	keyTelegramToken = "telegramToken"
	keyHost          = "host"
	keyDynDNS        = "dyndns"
	keyDomains       = "domains"
	keyOwnDomains    = "ownDomains"
	keyUpdate        = "update"
	keyStorage       = "storage"
	keyPeople        = "people"
	keyBackups       = "backups"
	keyBackupResults = "backupResults"
	keyStaticSites   = "staticSites"
	keyApps          = "apps"
	keyFunctions     = "functions"
	keyHostPrograms  = "hostPrograms"
	keyPoolAccess    = "poolAccess"
	keySecondSteps   = "secondSteps"
	keyAllowed       = "allowedAddresses"
	keyBrowsers      = "browsers"
	keyFirstRun      = "firstRun"
	keyAgentKeys     = "agentKeys"
)

var ranges = map[string]struct{ span, bucket time.Duration }{
	"1h":  {time.Hour, 30 * time.Second},
	"24h": {24 * time.Hour, 10 * time.Minute},
	"7d":  {7 * 24 * time.Hour, time.Hour},
}

var ErrBadRange = errors.New("This time range is not valid")

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	// Create the file first so that it, and SQLite's side files, are private from the start.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		PRAGMA journal_mode = WAL;
		CREATE TABLE IF NOT EXISTS metrics (ts INTEGER PRIMARY KEY, cpu REAL, mem REAL, disk REAL, rx REAL, tx REAL);
		CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, kind TEXT NOT NULL, message TEXT NOT NULL, ok INTEGER NOT NULL, person TEXT NOT NULL DEFAULT '');
		CREATE TABLE IF NOT EXISTS kv (key TEXT PRIMARY KEY, value TEXT NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("Could not open the database: %w", err)
	}
	if err := addPerson(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("Could not update the database: %w", err)
	}
	return &Store{db}, nil
}

// addPerson is for databases from before there were members.
func addPerson(db *sql.DB) error {
	var has bool
	err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('events') WHERE name = 'person'`).Scan(&has)
	if err == nil && !has {
		_, err = db.Exec(`ALTER TABLE events ADD COLUMN person TEXT NOT NULL DEFAULT ''`)
	}
	if err == nil { // finds the events of one person quickly, however many others there are
		_, err = db.Exec(`CREATE INDEX IF NOT EXISTS events_person ON events (person)`)
	}
	return err
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) AddMetrics(p Point) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO metrics VALUES (?,?,?,?,?,?)`, p.TS, p.CPU, p.Mem, p.Disk, p.RX, p.TX)
	return err
}

// History returns one point per bucket. Empty buckets stay null so that charts show downtime as a gap.
func (s *Store) History(name string, now time.Time) ([]Point, error) {
	r, ok := ranges[name]
	if !ok {
		return nil, ErrBadRange
	}
	bucket, end := r.bucket.Milliseconds(), now.UnixMilli()
	start := (end - r.span.Milliseconds()) / bucket * bucket
	var points []Point
	for t := start; t <= end-bucket; t += bucket {
		points = append(points, Point{TS: t})
	}
	rows, err := s.db.Query(`SELECT (ts - ?1) / ?2, AVG(cpu), AVG(mem), AVG(disk), AVG(rx), AVG(tx) FROM metrics WHERE ts >= ?1 GROUP BY 1`, start, bucket)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var p Point
		if err := rows.Scan(&i, &p.CPU, &p.Mem, &p.Disk, &p.RX, &p.TX); err != nil {
			return nil, err
		}
		if i < len(points) {
			p.TS = points[i].TS
			points[i] = p
		}
	}
	return points, rows.Err()
}

func (s *Store) AddEvent(kind EventKind, person, message string, ok bool) (Event, error) {
	e := Event{TS: time.Now().UnixMilli(), Kind: kind, Person: person, Message: message, OK: ok}
	res, err := s.db.Exec(`INSERT INTO events (ts, kind, message, ok, person) VALUES (?,?,?,?,?)`, e.TS, e.Kind, e.Message, e.OK, e.Person)
	if err != nil {
		return e, err
	}
	e.ID, err = res.LastInsertId()
	return e, err
}

// EventFilter leaves out events. The zero value finds all.
type EventFilter struct {
	Before int64   // only events with a lower ID; 0 for all
	Person *string // nil for everybody
	Kind   EventKind
}

// Events returns the newest ones.
func (s *Store) Events() ([]Event, error) { return s.FindEvents(EventFilter{}) }

// FindEvents returns at most 200, the newest first. The ID of the last one leads to the older ones.
func (s *Store) FindEvents(f EventFilter) ([]Event, error) {
	query, args := `SELECT id, ts, kind, message, ok, person FROM events WHERE id < ?`, []any{cmp.Or(f.Before, math.MaxInt64)}
	if f.Person != nil {
		query, args = query+` AND person = ?`, append(args, *f.Person)
	}
	if f.Kind != "" {
		query, args = query+` AND kind = ?`, append(args, f.Kind)
	}
	rows, err := s.db.Query(query+` ORDER BY id DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.TS, &e.Kind, &e.Message, &e.OK, &e.Person); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// EventPeople are the names of everybody who has events, also of people who are gone.
func (s *Store) EventPeople() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT person FROM events WHERE person != '' ORDER BY person`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	people := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		people = append(people, name)
	}
	return people, rows.Err()
}

func (s *Store) Prune(now time.Time) error {
	_, err1 := s.db.Exec(`DELETE FROM metrics WHERE ts < ?`, now.AddDate(0, 0, -8).UnixMilli())
	_, err2 := s.db.Exec(`DELETE FROM events WHERE ts < ?`, now.AddDate(0, 0, -90).UnixMilli())
	return errors.Join(err1, err2)
}

func (s *Store) get(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) set(key, value string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO kv VALUES (?,?)`, key, value)
	return err
}

func (s *Store) Settings() (Settings, error) {
	v := Settings{CPUPercent: 90, MemPercent: 90, DiskPercent: 85, SustainMinutes: 5, Sites: []string{}}
	raw, err := s.get(keySettings)
	if err != nil || raw == "" {
		return v, err
	}
	return v, json.Unmarshal([]byte(raw), &v)
}

func (s *Store) SaveSettings(v Settings) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.set(keySettings, string(raw))
}

// TelegramToken returns "" when no token is stored.
func (s *Store) TelegramToken() (string, error)  { return s.get(keyTelegramToken) }
func (s *Store) SetTelegramToken(t string) error { return s.set(keyTelegramToken, t) }

// Host reads the last known state of the computer that runs the VPS into value, which stays as it is when there is none.
func (s *Store) Host(value any) error    { return s.load(keyHost, value) }
func (s *Store) SetHost(value any) error { return s.save(keyHost, value) }

// DynDNS holds the domain name that follows the VPS.
func (s *Store) DynDNS(value any) error    { return s.load(keyDynDNS, value) }
func (s *Store) SetDynDNS(value any) error { return s.save(keyDynDNS, value) }

// Domains holds the domain names, and the tunnel at Cloudflare that brings visitors.
func (s *Store) Domains(value any) error    { return s.load(keyDomains, value) }
func (s *Store) SetDomains(value any) error { return s.save(keyDomains, value) }

// OwnDomains holds the names that developers have in Cloudflare accounts of their own, and nothing secret.
func (s *Store) OwnDomains(value any) error    { return s.load(keyOwnDomains, value) }
func (s *Store) SetOwnDomains(value any) error { return s.save(keyOwnDomains, value) }

// Update holds what the owner was told about new versions.
func (s *Store) Update(value any) error    { return s.load(keyUpdate, value) }
func (s *Store) SetUpdate(value any) error { return s.save(keyUpdate, value) }

// Storage holds the access keys that Storage has paused.
func (s *Store) Storage(value any) error    { return s.load(keyStorage, value) }
func (s *Store) SetStorage(value any) error { return s.save(keyStorage, value) }

// HostPrograms holds what the owner was told about updates of the programs on the computer that runs the VPS.
func (s *Store) HostPrograms(value any) error    { return s.load(keyHostPrograms, value) }
func (s *Store) SetHostPrograms(value any) error { return s.save(keyHostPrograms, value) }

// PoolAccess holds which projects have a key for Agent Pool, but never a key.
func (s *Store) PoolAccess(value any) error    { return s.load(keyPoolAccess, value) }
func (s *Store) SetPoolAccess(value any) error { return s.save(keyPoolAccess, value) }

// People holds the members and the hashes of their passwords.
func (s *Store) People(value any) error    { return s.load(keyPeople, value) }
func (s *Store) SetPeople(value any) error { return s.save(keyPeople, value) }

// SecondSteps holds what belongs to the authenticator apps of the people, with their secrets.
func (s *Store) SecondSteps(value any) error    { return s.load(keySecondSteps, value) }
func (s *Store) SetSecondSteps(value any) error { return s.save(keySecondSteps, value) }

// AgentKeys holds what the keys for agents may do, with a hash of each. They are not restored from a backup: one that was
// taken back since then would work again.
func (s *Store) AgentKeys(value any) error    { return s.load(keyAgentKeys, value) }
func (s *Store) SetAgentKeys(value any) error { return s.save(keyAgentKeys, value) }

// AllowedAddresses holds from where the owner may open the dashboard through the internet.
func (s *Store) AllowedAddresses(value any) error    { return s.load(keyAllowed, value) }
func (s *Store) SetAllowedAddresses(value any) error { return s.save(keyAllowed, value) }

// Browsers holds those that the owner has approved for the dashboard on the internet.
func (s *Store) Browsers(value any) error    { return s.load(keyBrowsers, value) }
func (s *Store) SetBrowsers(value any) error { return s.save(keyBrowsers, value) }

// FirstRun is true on a new VPS, until the owner has seen what the dashboard shows first.
func (s *Store) FirstRun(value *bool) error   { return s.load(keyFirstRun, value) }
func (s *Store) SetFirstRun(value bool) error { return s.save(keyFirstRun, value) }

// StaticSites holds the websites that are published from GitHub, with the variables for their builds.
func (s *Store) StaticSites(value any) error    { return s.load(keyStaticSites, value) }
func (s *Store) SetStaticSites(value any) error { return s.save(keyStaticSites, value) }

// Apps holds what projects run from GitHub, with the variables of the apps and the passwords of their databases.
func (s *Store) Apps(value any) error    { return s.load(keyApps, value) }
func (s *Store) SetApps(value any) error { return s.save(keyApps, value) }

// Functions holds the functions of all people, with their variables and the code that was written in the dashboard.
func (s *Store) Functions(value any) error    { return s.load(keyFunctions, value) }
func (s *Store) SetFunctions(value any) error { return s.save(keyFunctions, value) }

func (s *Store) load(key string, value any) error {
	raw, err := s.get(key)
	if err != nil || raw == "" {
		return err
	}
	return json.Unmarshal([]byte(raw), value)
}

func (s *Store) save(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.set(key, string(raw))
}

// Backups holds the schedule, and the place outside the VPS with its keys and password.
func (s *Store) Backups(value any) error    { return s.load(keyBackups, value) }
func (s *Store) SetBackups(value any) error { return s.save(keyBackups, value) }

// BackupsIn reads the same from a file that SaveCopy made.
func (s *Store) BackupsIn(path string, value any) error {
	if _, err := os.Stat(path); err != nil { // or Open would make an empty one
		return err
	}
	old, err := Open(path)
	if err != nil {
		return err
	}
	return errors.Join(old.Backups(value), old.Close())
}

// BackupResults holds how the last backups went.
func (s *Store) BackupResults(value any) error    { return s.load(keyBackupResults, value) }
func (s *Store) SetBackupResults(value any) error { return s.save(keyBackupResults, value) }

// restored are the values that a new VPS takes over from a backup as they are. People are not among them, because
// they are merged with the ones that exist. The schedule of the backups is not either, because it is kept together with the
// place outside: package backups takes it over. The rest belongs to one VPS only.
var restored = []string{keySettings, keyTelegramToken, keyDynDNS, keyDomains}

// SaveCopy writes a complete and consistent copy of the database to a new file, also while it is in use.
func (s *Store) SaveCopy(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	_, err = s.db.Exec(`VACUUM INTO ?`, path) // accepts an empty file
	return err
}

// Import takes over the settings from a file that SaveCopy made.
func (s *Store) Import(path string) error {
	if _, err := os.Stat(path); err != nil { // or ATTACH would make an empty one
		return err
	}
	if _, err := s.db.Exec(`ATTACH ? AS old`, path); err != nil {
		return err
	}
	keys, err := json.Marshal(restored)
	if err == nil {
		_, err = s.db.Exec(`INSERT OR REPLACE INTO main.kv SELECT key, value FROM old.kv WHERE key IN (SELECT value FROM json_each(?))`, string(keys))
	}
	_, detached := s.db.Exec(`DETACH old`)
	return errors.Join(err, detached)
}
