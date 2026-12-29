// Command vps-release signs new versions for the VPS. It runs on the owner's computer:
//
//	go run ./cmd/vps-release key      once: makes the key
//	go run ./cmd/vps-release check    is the key there, and the one that this program trusts?
//	go run ./cmd/vps-release sign VERSION ARCH ARCHIVE NOTES MANIFEST
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"vps-control/internal/update"
)

const publicFile = "internal/update/release.pub"

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	key := flag.String("key", filepath.Join(home, ".vps-control", "release.key"), "file khóa bí mật")
	flag.Parse()
	switch {
	case flag.Arg(0) == "key" && flag.NArg() == 1:
		err = makeKey(*key)
	case flag.Arg(0) == "check" && flag.NArg() == 1:
		_, err = readKey(*key)
	case flag.Arg(0) == "sign" && flag.NArg() == 6:
		err = sign(*key, flag.Arg(1), flag.Arg(2), flag.Arg(3), flag.Arg(4), flag.Arg(5))
	default:
		fmt.Fprintln(os.Stderr, "Cách dùng: vps-release [-key FILE] key | check | sign PHIÊN_BẢN KIẾN_TRÚC FILE_NÉN FILE_GHI_CHÚ FILE_KẾT_QUẢ")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Lỗi:", err)
		os.Exit(1)
	}
}

func makeKey(path string) error {
	if _, err := os.Stat(publicFile); err != nil {
		return errors.New("hãy chạy lệnh này trong thư mục của project")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // never replaces a key
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("đã có khóa ở %s, không tạo khóa mới", path)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(file, base64.StdEncoding.EncodeToString(private.Seed()))
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.WriteFile(publicFile, []byte(base64.StdEncoding.EncodeToString(public)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("Khóa bí mật: %s\nHãy sao lưu file này ở nơi an toàn, không đưa lên git và không gửi cho ai.\nKhóa công khai: %s. Hãy commit file này.\n", path, publicFile)
	return nil
}

// readKey also refuses a key that no VPS would believe.
func readKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("chưa có khóa phát hành ở %s. Tạo một lần bằng: go run ./cmd/vps-release key", path)
	}
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("người khác trên máy này đọc được %s. Sửa bằng: chmod 600 '%s'", path, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s không phải là khóa phát hành", path)
	}
	key := ed25519.NewKeyFromSeed(seed)
	if public, err := update.PublicKey(); err != nil || !public.Equal(key.Public()) {
		return nil, fmt.Errorf("khóa ở %s không khớp với %s. Mọi VPS sẽ từ chối bản phát hành này", path, publicFile)
	}
	return key, nil
}

func sign(keyFile, version, arch, archive, notesFile, manifest string) error {
	key, err := readKey(keyFile)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(archive)
	if err != nil {
		return err
	}
	notes, err := os.ReadFile(notesFile)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	sealed, err := update.Seal(update.Release{
		Version: version, Arch: arch, Size: int64(len(raw)), SHA256: hex.EncodeToString(sum[:]), Notes: strings.TrimSpace(string(notes)),
	}, key)
	if err != nil {
		return err
	}
	return os.WriteFile(manifest, sealed, 0o644)
}
