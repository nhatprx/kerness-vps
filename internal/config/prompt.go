package config

import (
	"fmt"
	"os"

	"golang.org/x/term"
)

// AskPassword returns "" when the existing password is kept.
func AskPassword(exists bool) (string, error) {
	read := func(prompt string) (string, error) {
		fmt.Print(prompt + ": ")
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		return string(raw), err
	}
	prompt := fmt.Sprintf("Mật khẩu dashboard (tối thiểu %d ký tự", MinPasswordLength)
	if exists {
		prompt += ", Enter để giữ nguyên"
	}
	for {
		first, err := read(prompt + ")")
		if err != nil || (first == "" && exists) {
			return "", err
		}
		if len([]rune(first)) < MinPasswordLength {
			fmt.Println("  Quá ngắn.")
			continue
		}
		second, err := read("Nhập lại mật khẩu")
		if err != nil {
			return "", err
		}
		if first == second {
			return first, nil
		}
		fmt.Println("  Không khớp.")
	}
}
