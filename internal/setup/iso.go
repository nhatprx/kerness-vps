package setup

import (
	"bytes"
	"encoding/binary"
	"maps"
	"slices"
	"strings"
)

const sector = 2048

// iso makes a CD with these files in its only directory. Linux shows the names in lower case.
func iso(label string, files map[string][]byte) []byte {
	const (
		descriptor = 16 + iota // the first 16 sectors are reserved
		end
		tableLittle
		tableBig
		root
		content
	)
	names := slices.Sorted(maps.Keys(files))
	var dir, body bytes.Buffer
	dir.Write(isoEntry("\x00", root, sector, true))
	dir.Write(isoEntry("\x01", root, sector, true))
	for _, name := range names {
		data := files[name]
		dir.Write(isoEntry(strings.ToUpper(name)+";1", content+body.Len()/sector, len(data), false))
		body.Write(data)
		body.Write(make([]byte, (sector-len(data)%sector)%sector))
	}
	if dir.Len() > sector {
		panic("setup: too many files for one CD directory")
	}

	cd := make([]byte, content*sector, content*sector+body.Len())
	at := func(sectorNumber int) []byte { return cd[sectorNumber*sector:][:sector] }
	d := at(descriptor)
	copy(d, "\x01CD001\x01")
	for _, text := range []struct{ from, to int }{{8, 40}, {40, 72}, {190, 813}} {
		copy(d[text.from:text.to], strings.Repeat(" ", text.to-text.from))
	}
	copy(d[40:], label)
	both32(d[80:], content+body.Len()/sector)
	both16(d[120:], 1)
	both16(d[124:], 1)
	both16(d[128:], sector)
	table := []byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	both32(d[132:], len(table))
	binary.LittleEndian.PutUint32(d[140:], tableLittle)
	binary.BigEndian.PutUint32(d[148:], tableBig)
	copy(d[156:], isoEntry("\x00", root, sector, true))
	for _, when := range []int{813, 830, 847, 864} { // not specified
		copy(d[when:], strings.Repeat("0", 16))
	}
	d[881] = 1
	copy(at(end), "\xffCD001\x01")
	binary.LittleEndian.PutUint32(table[2:], root)
	binary.LittleEndian.PutUint16(table[6:], 1)
	copy(at(tableLittle), table)
	binary.BigEndian.PutUint32(table[2:], root)
	binary.BigEndian.PutUint16(table[6:], 1)
	copy(at(tableBig), table)
	copy(at(root), dir.Bytes())
	return append(cd, body.Bytes()...)
}

func isoEntry(name string, at, size int, isDir bool) []byte {
	e := make([]byte, 33+len(name)+(len(name)+1)%2)
	e[0] = byte(len(e))
	both32(e[2:], at)
	both32(e[10:], size)
	copy(e[18:], []byte{126, 1, 1}) // 1 January 2026
	if isDir {
		e[25] = 2
	}
	both16(e[28:], 1)
	e[32] = byte(len(name))
	copy(e[33:], name)
	return e
}

// CDs store numbers twice, in both byte orders.
func both32(into []byte, n int) {
	binary.LittleEndian.PutUint32(into, uint32(n))
	binary.BigEndian.PutUint32(into[4:], uint32(n))
}

func both16(into []byte, n int) {
	binary.LittleEndian.PutUint16(into, uint16(n))
	binary.BigEndian.PutUint16(into[2:], uint16(n))
}
