// Package stats keeps what the VPS, the projects and the static sites have used, and how many visitors came. From that it
// tells whether each of them is well, and when it may run out of memory or disk.
//
// It has a database of its own. Nothing in it is needed to run the VPS, so it is in no backup, and a damaged one is made
// anew.
package stats

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"vps-control/internal/traffic"
)

const (
	File = "stats.db"

	// Times in the database are minutes since 1970.
	hour = 60
	day  = 24 * hour

	detailFor = 7 * day
	hoursFor  = 30 * day
	// slot is how long one sketch of visitors is for, in detail. They are large, so only the last days have them.
	slot        = 5
	sketchesFor = 2*day + hour

	pageSize = 4096
	// mostBytes is where writing ends. Before that, at enough, the oldest details go.
	mostBytes = 256 << 20
	enough    = 192 << 20

	mostInMemory = 32 << 20
)

const tables = `
	CREATE TABLE IF NOT EXISTS usage (name TEXT, at INTEGER, cpu REAL, mem INTEGER, swap INTEGER, room INTEGER, disk INTEGER, rx INTEGER, tx INTEGER, kills INTEGER, PRIMARY KEY (name, at)) WITHOUT ROWID;
	CREATE TABLE IF NOT EXISTS usage_hours (name TEXT, at INTEGER, cpu REAL, mem INTEGER, swap INTEGER, room INTEGER, disk INTEGER, rx INTEGER, tx INTEGER, kills INTEGER, minutes INTEGER, PRIMARY KEY (name, at)) WITHOUT ROWID;
	CREATE TABLE IF NOT EXISTS requests (name TEXT, port INTEGER, at INTEGER, data BLOB, PRIMARY KEY (name, port, at)) WITHOUT ROWID;
	CREATE TABLE IF NOT EXISTS requests_hours (name TEXT, port INTEGER, at INTEGER, data BLOB, PRIMARY KEY (name, port, at)) WITHOUT ROWID;
	CREATE TABLE IF NOT EXISTS visitors (name TEXT, size INTEGER, at INTEGER, data BLOB, PRIMARY KEY (name, size, at)) WITHOUT ROWID;
	CREATE TABLE IF NOT EXISTS seen (file TEXT PRIMARY KEY, at INTEGER) WITHOUT ROWID;
	CREATE INDEX IF NOT EXISTS usage_at ON usage (at);
	CREATE INDEX IF NOT EXISTS requests_at ON requests (at);`

// The names in the database. A project and a site can have the same name.
const (
	vpsName  = "v"
	poolName = "pool" // the disk that the projects share
)

func projectName(name string) string { return "p:" + name }
func siteName(name string) string    { return "s:" + name }

type database struct{ *sql.DB }

func open(path string) (database, error) {
	db, err := openOnce(path)
	if err == nil {
		return db, nil
	}
	for _, end := range []string{"", "-wal", "-shm"} {
		if gone := os.Remove(path + end); gone != nil && !errors.Is(gone, os.ErrNotExist) {
			return db, errors.Join(err, gone)
		}
	}
	return openOnce(path)
}

func openOnce(path string) (database, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return database{}, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // private from the start, with its side files
	if err != nil {
		return database{}, err
	}
	f.Close()
	db, err := sql.Open("sqlite", path+fmt.Sprintf("?_pragma=busy_timeout(5000)&_pragma=page_size(%d)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=max_page_count(%d)", pageSize, mostBytes/pageSize))
	if err != nil {
		return database{}, err
	}
	db.SetMaxOpenConns(4)
	return prepare(db)
}

// inMemory is for when there is no place for a file. The dashboard is needed most when the disk has a problem.
func inMemory() (database, error) {
	db, err := sql.Open("sqlite", fmt.Sprintf(":memory:?_pragma=page_size(%d)&_pragma=max_page_count(%d)", pageSize, mostInMemory/pageSize))
	if err != nil {
		return database{}, err
	}
	db.SetMaxOpenConns(1) // each one would have a database of its own
	return prepare(db)
}

func prepare(db *sql.DB) (_ database, err error) {
	var state string
	if err = db.QueryRow(`PRAGMA quick_check(1)`).Scan(&state); err == nil && state != "ok" {
		err = errors.New(state)
	}
	if err == nil {
		_, err = db.Exec(tables)
	}
	if err != nil {
		db.Close()
		return database{}, fmt.Errorf("Could not open the statistics: %w", err)
	}
	return database{db}, nil
}

// usage is one row. What is not known is nil.
type usage struct {
	at                    int64
	cpu                   *float64 // percent of what it may use
	mem, swap, room, disk *int64
	rx, tx                *int64 // bytes in this time
	kills                 int64
	minutes               int64
}

const usageColumns = `at, cpu, mem, swap, room, disk, rx, tx, kills`

func (db database) addUsage(name string, u usage) error {
	_, err := db.Exec(`INSERT OR REPLACE INTO usage (name, `+usageColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?)`, name, u.at, u.cpu, u.mem, u.swap, u.room, u.disk, u.rx, u.tx, u.kills)
	return err
}

// usageOf reads from the minutes as far as they go back, and before that from the hours.
func (db database) usageOf(name string, from, to, detail int64) (list []usage, err error) {
	rows, err := db.Query(`SELECT `+usageColumns+`, minutes FROM usage_hours WHERE name = ?1 AND at >= ?2 AND at < min(?3, ?4)
		UNION ALL SELECT `+usageColumns+`, 1 FROM usage WHERE name = ?1 AND at >= max(?2, ?4) AND at < ?3`, name, from, to, detail)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u usage
		if err := rows.Scan(&u.at, &u.cpu, &u.mem, &u.swap, &u.room, &u.disk, &u.rx, &u.tx, &u.kills, &u.minutes); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

// visits is what came to one port in one row, or the sum of several.
type visits struct {
	requests, visitors int64 // visitors only counts within a minute
	status             [6]int64
	millis             float64
	slow               [traffic.Steps]int64
	in, out            int64
}

func (v *visits) add(o visits) {
	v.requests += o.requests
	v.visitors += o.visitors
	for i, n := range o.status {
		v.status[i] += n
	}
	v.millis += o.millis
	for i, n := range o.slow {
		v.slow[i] += n
	}
	v.in, v.out = v.in+o.in, v.out+o.out
}

func (v visits) bytes() (raw []byte) {
	put := func(list ...int64) {
		for _, n := range list {
			raw = binary.AppendUvarint(raw, uint64(max(0, n)))
		}
	}
	put(v.requests, v.visitors, int64(math.Round(v.millis)), v.in, v.out)
	put(v.status[:]...)
	put(v.slow[:]...)
	return raw
}

func readVisits(raw []byte) (v visits) {
	next := func() int64 {
		n, size := binary.Uvarint(raw)
		raw = raw[max(0, size):]
		return int64(n)
	}
	v.requests, v.visitors, v.millis, v.in, v.out = next(), next(), float64(next()), next(), next()
	for i := range v.status {
		v.status[i] = next()
	}
	for i := range v.slow {
		v.slow[i] = next()
	}
	return v
}

type visitRow struct {
	port int
	at   int64
	visits
}

func (db database) visitsOf(name string, from, to, detail int64) (list []visitRow, err error) {
	rows, err := db.Query(`SELECT port, at, data FROM requests_hours WHERE name = ?1 AND at >= ?2 AND at < min(?3, ?4)
		UNION ALL SELECT port, at, data FROM requests WHERE name = ?1 AND at >= max(?2, ?4) AND at < ?3`, name, from, to, detail)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r visitRow
		var raw []byte
		if err := rows.Scan(&r.port, &r.at, &raw); err != nil {
			return nil, err
		}
		r.visits = readVisits(raw)
		list = append(list, r)
	}
	return list, rows.Err()
}

type sketchRow struct {
	at     int64
	sketch traffic.Sketch
}

func (db database) sketchesOf(name string, size, from, to int64) (list []sketchRow, err error) {
	rows, err := db.Query(`SELECT at, data FROM visitors WHERE name = ? AND size = ? AND at + size > ? AND at < ? ORDER BY at`, name, size, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r sketchRow
		var raw []byte
		if err := rows.Scan(&r.at, &raw); err != nil {
			return nil, err
		}
		if r.sketch, err = traffic.ReadSketch(raw); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// addMinute takes in one file of the counters, once. isWanted leaves out what does not exist any more.
func (db database) addMinute(file string, m traffic.Minute, isWanted func(t traffic.Target, minute int64) bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	done, err := tx.Exec(`INSERT OR IGNORE INTO seen VALUES (?, ?)`, file, m.Minute)
	if err != nil {
		return err
	}
	if n, err := done.RowsAffected(); err != nil || n == 0 {
		return err
	}
	for _, c := range m.Counts {
		if !isWanted(c.Target, m.Minute) {
			continue
		}
		name := projectName(c.Name)
		if c.Kind == traffic.OfSite {
			name = siteName(c.Name)
		}
		now := visits{requests: c.Requests, visitors: c.Visitors.Estimate(), status: c.Status, millis: c.Millis, slow: c.Slow, in: c.In, out: c.Out}
		var before []byte
		if err := tx.QueryRow(`SELECT data FROM requests WHERE name = ? AND port = ? AND at = ?`, name, c.Port, m.Minute).Scan(&before); err == nil {
			now.add(readVisits(before))
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO requests VALUES (?,?,?,?)`, name, c.Port, m.Minute, now.bytes()); err != nil {
			return err
		}
		for _, size := range []int64{slot, hour} {
			at, all := m.Minute/size*size, c.Visitors
			var before []byte
			if err := tx.QueryRow(`SELECT data FROM visitors WHERE name = ? AND size = ? AND at = ?`, name, size, at).Scan(&before); err == nil {
				old, err := traffic.ReadSketch(before)
				if err != nil {
					return err
				}
				old.Merge(all)
				all = old
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if raw := all.Bytes(); len(raw) > 0 {
				if _, err := tx.Exec(`INSERT OR REPLACE INTO visitors VALUES (?,?,?,?)`, name, size, at, raw); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

// sumUp makes the hours of the last day again. They stay the same when they are complete, and counts can come late.
func (db database) sumUp(now int64) error {
	from, to := (now-day)/hour*hour, now/hour*hour
	_, err := db.Exec(`INSERT OR REPLACE INTO usage_hours SELECT name, at / 60 * 60, AVG(cpu), CAST(AVG(mem) AS INTEGER), CAST(AVG(swap) AS INTEGER), CAST(AVG(room) AS INTEGER),
		CAST(AVG(disk) AS INTEGER), SUM(rx), SUM(tx), SUM(kills), COUNT(*) FROM usage WHERE at >= ? AND at < ? GROUP BY name, at / 60`, from, to)
	if err != nil {
		return err
	}
	rows, err := db.Query(`SELECT name, port, at, data FROM requests WHERE at >= ? AND at < ?`, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	type key struct {
		name string
		port int
		at   int64
	}
	sums := map[key]visits{}
	for rows.Next() {
		var k key
		var raw []byte
		if err := rows.Scan(&k.name, &k.port, &k.at, &raw); err != nil {
			return err
		}
		k.at = k.at / hour * hour
		sum := sums[k]
		sum.add(readVisits(raw))
		sums[k] = sum
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, sum := range sums {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO requests_hours VALUES (?,?,?,?)`, k.name, k.port, k.at, sum.bytes()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (db database) prune(now int64) error {
	remove := func(detail, hours int64) error {
		var errs []error
		for query, before := range map[string]int64{
			`DELETE FROM usage WHERE at < ?`: now - detail, `DELETE FROM requests WHERE at < ?`: now - detail,
			`DELETE FROM visitors WHERE size = 5 AND at < ?`: now - min(detail, sketchesFor), `DELETE FROM visitors WHERE size = 60 AND at < ?`: now - hours,
			`DELETE FROM usage_hours WHERE at < ?`: now - hours, `DELETE FROM requests_hours WHERE at < ?`: now - hours, `DELETE FROM seen WHERE at < ?`: now - day,
		} {
			_, err := db.Exec(query, before)
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	if err := remove(detailFor, hoursFor); err != nil {
		return err
	}
	for days := int64(6); days >= 1; days-- {
		var pages, free int64
		if err := errors.Join(db.QueryRow(`PRAGMA page_count`).Scan(&pages), db.QueryRow(`PRAGMA freelist_count`).Scan(&free)); err != nil {
			return err
		}
		if (pages-free)*pageSize < enough {
			return nil
		}
		if err := remove(days*day, days*4*day); err != nil {
			return err
		}
	}
	return nil
}

func (db database) forget(name string) error {
	var errs []error
	for _, table := range []string{"usage", "usage_hours", "requests", "requests_hours", "visitors"} {
		_, err := db.Exec(`DELETE FROM `+table+` WHERE name = ?`, name)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// names have data, with the last minute of it.
func (db database) names() (map[string]int64, error) {
	rows, err := db.Query(`SELECT name, max(at) FROM (SELECT name, max(at) AS at FROM usage_hours GROUP BY name UNION ALL SELECT name, max(at) FROM requests_hours GROUP BY name) GROUP BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := map[string]int64{}
	for rows.Next() {
		var name string
		var at int64
		if err := rows.Scan(&name, &at); err != nil {
			return nil, err
		}
		list[name] = at
	}
	return list, rows.Err()
}

// first is the earliest minute that there is something about, or 0.
func (db database) first(name string) (at int64, err error) {
	err = db.QueryRow(`SELECT coalesce(min(at), 0) FROM (SELECT min(at) AS at FROM usage WHERE name = ?1 UNION ALL SELECT min(at) FROM usage_hours WHERE name = ?1)`, name).Scan(&at)
	return at, err
}

func minuteOf(t time.Time) int64 { return t.Unix() / 60 }
