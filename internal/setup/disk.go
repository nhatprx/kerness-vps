// Package setup holds the parts of the installer that are the same on every system: the disk of the VPS,
// and what the VPS does when it starts for the first time.
package setup

import (
	"compress/flate"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	megabyte   = 1 << 20
	offsetMask = 0x00fffffffffffe00 // the part of a table entry that is a position in the file

	compressedCluster = 1 << 62
	zeroCluster       = 1
)

var errImage = errors.New("The Ubuntu file has a format that is not supported")

// qcow2 reads the disk images that Ubuntu publishes.
type qcow2 struct {
	file        io.ReaderAt
	size        int64
	clusterBits uint
	l1          []uint64
}

func openQcow2(file io.ReaderAt) (*qcow2, error) {
	var h struct {
		Magic, Version        uint32
		BackingOffset         uint64
		BackingSize           uint32
		ClusterBits           uint32
		Size                  uint64
		Encryption, L1Size    uint32
		L1Offset              uint64
		RefcountOffset        uint64
		RefcountClusters      uint32
		Snapshots             uint32
		SnapshotsOffset       uint64
		Incompatible          uint64
		Compatible, AutoClear uint64
	}
	if err := binary.Read(io.NewSectionReader(file, 0, 1<<10), binary.BigEndian, &h); err != nil {
		return nil, err
	}
	const dirty = 1 // only concerns the reference counts, which are not used here
	switch {
	case h.Magic != 0x514649fb, h.Version != 2 && h.Version != 3, h.ClusterBits < 9, h.ClusterBits > 21,
		h.BackingOffset != 0, h.Encryption != 0, h.Version == 3 && h.Incompatible&^dirty != 0, h.Size == 0, h.Size > 1<<40:
		return nil, errImage
	}
	q := &qcow2{file: file, size: int64(h.Size), clusterBits: uint(h.ClusterBits)}
	perTable := int64(1) << (2*q.clusterBits - 3) // bytes of disk behind one entry
	q.l1 = make([]uint64, (q.size+perTable-1)/perTable)
	if int(h.L1Size) < len(q.l1) {
		return nil, errImage
	}
	return q, q.table(int64(h.L1Offset), q.l1)
}

func (q *qcow2) table(at int64, into []uint64) error {
	return binary.Read(io.NewSectionReader(q.file, at, int64(len(into))*8), binary.BigEndian, into)
}

// each calls write for every cluster that holds data. The rest of the disk is zero.
func (q *qcow2) each(write func(at int64, data []byte) error, progress func(done, total int64)) error {
	clusterSize := int64(1) << q.clusterBits
	l2 := make([]uint64, clusterSize/8)
	data := make([]byte, clusterSize)
	for i, entry := range q.l1 {
		start := int64(i) * int64(len(l2)) * clusterSize
		progress(start, q.size)
		if entry&offsetMask == 0 {
			continue
		}
		if err := q.table(int64(entry&offsetMask), l2); err != nil {
			return err
		}
		for j, entry := range l2 {
			at := start + int64(j)*clusterSize
			if at >= q.size {
				break
			}
			switch {
			case entry&compressedCluster != 0:
				if err := q.inflate(entry, data); err != nil {
					return err
				}
			case entry&zeroCluster != 0 || entry&offsetMask == 0:
				continue
			default:
				// The last cluster of the file may be cut short.
				n, err := q.file.ReadAt(data, int64(entry&offsetMask))
				if err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				clear(data[n:])
			}
			if err := write(at, data[:min(clusterSize, q.size-at)]); err != nil {
				return err
			}
		}
	}
	progress(q.size, q.size)
	return nil
}

func (q *qcow2) inflate(entry uint64, into []byte) error {
	offsetBits := 62 - (q.clusterBits - 8)
	at := int64(entry & (1<<offsetBits - 1))
	sectors := int64(entry&(compressedCluster-1)) >> offsetBits
	size := (sectors+1)*512 - at%512
	if _, err := io.ReadFull(flate.NewReader(io.NewSectionReader(q.file, at, size)), into); err != nil {
		return fmt.Errorf("Could not unpack Ubuntu: %w", err)
	}
	return nil
}

// Disk is where WriteVHD and WriteRaw put their result.
type Disk interface {
	io.WriterAt
	Truncate(size int64) error
}

// WriteVHD turns Ubuntu's image into a disk that Hyper-V reads.
func WriteVHD(image io.ReaderAt, disk Disk, progress func(done, total int64)) error {
	size, err := writeRaw(image, disk, progress)
	if err != nil {
		return err
	}
	_, err = disk.WriteAt(vhdFooter(size), size)
	return err
}

// WriteRaw turns Ubuntu's image into the plain content of a disk, for QEMU and vfkit. What holds no data stays a hole in
// the file. The caller makes the file as large as the disk of the VPS shall be; Ubuntu fills it at its first start.
func WriteRaw(image io.ReaderAt, disk Disk, progress func(done, total int64)) error {
	_, err := writeRaw(image, disk, progress)
	return err
}

func writeRaw(image io.ReaderAt, disk Disk, progress func(done, total int64)) (size int64, err error) {
	q, err := openQcow2(image)
	if err != nil {
		return 0, err
	}
	size = (q.size + megabyte - 1) / megabyte * megabyte
	if err := disk.Truncate(size); err != nil {
		return 0, err
	}
	return size, q.each(func(at int64, data []byte) error {
		_, err := disk.WriteAt(data, at)
		return err
	}, progress)
}

// vhdFooter is all that tells a fixed-size VHD from the plain content of a disk.
func vhdFooter(size int64) []byte {
	f := make([]byte, 512)
	copy(f, "conectix")
	binary.BigEndian.PutUint32(f[8:], 2)
	binary.BigEndian.PutUint32(f[12:], 0x10000)
	binary.BigEndian.PutUint64(f[16:], ^uint64(0)) // no further header
	copy(f[28:], "vpsc")
	copy(f[36:], "Wi2k")
	binary.BigEndian.PutUint64(f[40:], uint64(size))
	binary.BigEndian.PutUint64(f[48:], uint64(size))
	const heads, sectors = 16, 63 // a geometry from the days of cylinders; nothing here depends on it
	binary.BigEndian.PutUint16(f[56:], uint16(min(size/512/heads/sectors, 65535)))
	f[58], f[59] = heads, sectors
	binary.BigEndian.PutUint32(f[60:], 2) // fixed size
	_, _ = rand.Read(f[68:84])            // never fails
	var sum uint32
	for _, b := range f {
		sum += uint32(b)
	}
	binary.BigEndian.PutUint32(f[64:], ^sum)
	return f
}
