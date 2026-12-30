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

const API = "https://api.telegram.org"

type message struct {
	text  string
	quiet bool
}

// Telegram mengirim pesan dari antrean di latar belakang.
type Telegram struct {
	endpoint, chatID string
	http             *http.Client
	queue            chan message
	done             chan struct{}
	waits            []time.Duration // jeda sebelum mencoba lagi
}

// NewTelegram mengembalikan nil bila token atau chat ID kosong; nil aman dipakai.
func NewTelegram(baseURL, token, chatID string) *Telegram {
	if token == "" || chatID == "" {
		return nil
	}
	t := &Telegram{endpoint: baseURL + "/bot" + token + "/sendMessage", chatID: chatID,
		http: webclient.New(10*time.Second, true), queue: make(chan message, 64), done: make(chan struct{}),
		waits: []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute}}
	go func() {
		defer close(t.done)
		for msg := range t.queue {
			err := t.post(context.Background(), msg)
			for i := 0; i < len(t.waits) && retry(err); i++ {
				time.Sleep(t.waits[i])
				err = t.post(context.Background(), msg)
			}
			if err != nil {
				log.Printf("telegram: %v", err)
			}
		}
	}()
	return t
}

// Notify tidak pernah menunggu; pesan dibuang bila antrean penuh.
func (t *Telegram) Notify(msg string) { t.push(message{text: msg}) }

// Quiet seperti Notify, tetapi ponsel tidak berbunyi. Untuk laporan rutin.
func (t *Telegram) Quiet(msg string) { t.push(message{msg, true}) }

func (t *Telegram) push(msg message) {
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

type refused struct {
	code int
	why  string
}

func (r *refused) Error() string {
	hint := ""
	switch r.code {
	case http.StatusUnauthorized, http.StatusNotFound:
		hint = "; periksa TELEGRAM_BOT_TOKEN"
	case http.StatusBadRequest, http.StatusForbidden:
		hint = "; buka bot di Telegram, tekan Start, lalu periksa TELEGRAM_CHAT_ID"
	}
	return fmt.Sprintf("HTTP %d %.200q%s", r.code, r.why, hint)
}

// retry: token atau chat yang salah tidak akan membaik dengan dicoba lagi.
func retry(err error) bool {
	var r *refused
	if errors.As(err, &r) {
		return r.code == http.StatusTooManyRequests || r.code >= 500
	}
	return err != nil
}

// Send mengirim satu pesan dan menunggu jawabannya.
func (t *Telegram) Send(ctx context.Context, msg string) error {
	return t.post(ctx, message{text: msg})
}

func (t *Telegram) post(ctx context.Context, msg message) error {
	body, _ := json.Marshal(map[string]any{"chat_id": t.chatID, "text": msg.text, "disable_notification": msg.quiet})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("alamat Telegram tidak valid") // error aslinya memuat token
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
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
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&r) // tanpa alasan pun kodenya cukup
		return &refused{resp.StatusCode, r.Description}
	}
	return nil
}
