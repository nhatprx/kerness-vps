package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

var errTelegramUnset = errors.New("chưa cấu hình Telegram")

// SendTelegram returns errTelegramUnset when the token or chat ID is missing.
func (m *Monitor) SendTelegram(ctx context.Context, text string) error {
	token, err := m.store.TelegramToken()
	if err != nil {
		return err
	}
	settings, err := m.store.Settings()
	if err != nil {
		return err
	}
	if token == "" || settings.TelegramChatID == "" {
		return errTelegramUnset
	}
	body, err := json.Marshal(map[string]string{"chat_id": settings.TelegramChatID, "text": text})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Errors below never include the original one: it contains the URL, and the URL contains the token.
	failed := errors.New("không kết nối được tới Telegram")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return failed
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return failed
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Telegram từ chối (%d), kiểm tra token và chat ID", res.StatusCode)
	}
	return nil
}
