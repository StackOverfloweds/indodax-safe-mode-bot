// Package notify mengirim pemberitahuan tanpa menghambat trading.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"safe-mode/internal/webclient"
)

// Telegram mengirim pesan dari antrean di latar belakang.
type Telegram struct {
	endpoint, chatID string
	http             *http.Client
	queue            chan string
	done             chan struct{}
}

// NewTelegram mengembalikan nil bila token atau chat ID kosong; nil aman dipakai.
func NewTelegram(baseURL, token, chatID string) *Telegram {
	if token == "" || chatID == "" {
		return nil
	}
	t := &Telegram{endpoint: baseURL + "/bot" + token + "/sendMessage", chatID: chatID,
		http: webclient.New(10*time.Second, true), queue: make(chan string, 64), done: make(chan struct{})}
	go func() {
		defer close(t.done)
		for msg := range t.queue {
			if err := t.send(msg); err != nil {
				log.Printf("telegram: %v", err)
			}
		}
	}()
	return t
}

// Notify tidak pernah menunggu; pesan dibuang bila antrean penuh.
func (t *Telegram) Notify(msg string) {
	if t == nil {
		return
	}
	select {
	case t.queue <- msg:
	default:
		log.Print("telegram: antrean penuh, pesan dibuang")
	}
}

// Close menunggu antrean habis sampai ctx berakhir. Jangan memanggil Notify sesudahnya.
func (t *Telegram) Close(ctx context.Context) {
	if t == nil {
		return
	}
	close(t.queue)
	select {
	case <-t.done:
	case <-ctx.Done():
	}
}

func (t *Telegram) send(msg string) error {
	body, _ := json.Marshal(map[string]string{"chat_id": t.chatID, "text": msg})
	resp, err := t.http.Post(t.endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		// url.Error memuat URL lengkap, termasuk token bot.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var r struct {
			Description string `json:"description"`
		}
		json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&r) // tanpa alasan pun kodenya cukup
		return fmt.Errorf("HTTP %d %.200q", resp.StatusCode, r.Description)
	}
	return nil
}
