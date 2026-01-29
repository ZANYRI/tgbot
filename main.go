package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/joho/godotenv"
)

var (
	activeDownloads int64
	totalDownloads  int64
	successfulSends int64
	failedSends     int64
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println(".env file not found, will read environment variables directly")
	}
	startTime := time.Now()

	token := os.Getenv("TELEGRAM_TOKEN")
	if token == "" {
		log.Fatal("TELEGRAM_TOKEN is not set. Put it into .env or environment")
	}

	bot, err := gotgbot.NewBot(token, nil)
	if err != nil {
		log.Fatalf("failed to create bot: %v", err)
	}

	if _, err := exec.LookPath("yt-dlp"); err != nil {
		log.Fatal("yt-dlp not found in PATH. Install it (https://github.com/yt-dlp/yt-dlp) and make sure it's available in PATH")
	}

	maxFilesize := os.Getenv("MAX_FILESIZE")
	if maxFilesize == "" {
		maxFilesize = "50M"
	}

	// max concurrent downloads
	numStr := os.Getenv("MAX_CONCURRENT_DOWNLOADS")
	num := 2
	if numStr != "" {
		if v, err := strconv.Atoi(numStr); err == nil && v > 0 {
			num = v
		} else {
			log.Printf("invalid MAX_CONCURRENT_DOWNLOADS, using default %d", num)
		}
	}
	semaphore := make(chan struct{}, num)
	log.Printf("Max concurrent downloads: %d", num)

	ctx := context.Background()

	// Try to get bot info
	if me, err := bot.GetMeWithContext(ctx, nil); err == nil && me != nil {
		log.Printf("Authorized on account %s", me.Username)
	} else if err != nil {
		log.Printf("Authorized (GetMe failed: %v)", err)
	}

	// Create dispatcher and updater
	d := ext.NewDispatcher(nil)
	u := ext.NewUpdater(d, nil)

	// start simple status HTTP server
	go func() {
		statusPort := os.Getenv("STATUS_PORT")
		if statusPort == "" {
			statusPort = "8080"
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("ok"))
		})
		mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
			st := map[string]interface{}{
				"uptime":             time.Since(startTime).String(),
				"active_downloads":   atomic.LoadInt64(&activeDownloads),
				"total_downloads":    atomic.LoadInt64(&totalDownloads),
				"successful_sends":   atomic.LoadInt64(&successfulSends),
				"failed_sends":       atomic.LoadInt64(&failedSends),
				"max_concurrent_env": os.Getenv("MAX_CONCURRENT_DOWNLOADS"),
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(st)
		})
		addr := ":" + statusPort
		log.Printf("Status server listening on %s", addr)
		if err := http.ListenAndServe(addr, mux); err != nil {
			log.Printf("status server error: %v", err)
		}
	}()

	// Auto-download shorts? default true; set AUTO_DOWNLOAD_SHORTS=false to disable
	autoShorts := true
	if v := os.Getenv("AUTO_DOWNLOAD_SHORTS"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			autoShorts = b
		}
	}
	log.Printf("AUTO_DOWNLOAD_SHORTS=%v", autoShorts)

	// YouTube Shorts regex (matches youtube.com/shorts/...) only
	re := regexp.MustCompile(`(?i)(https?://(?:www\.)?(?:youtube\.com|m\.youtube\.com)/shorts/[A-Za-z0-9_-]+(?:[^\s]*)?)`)

	d.AddHandler(handlers.NewMessage(func(msg *gotgbot.Message) bool { return true }, func(b *gotgbot.Bot, c *ext.Context) error {
		msg := c.EffectiveMessage
		if msg == nil {
			return nil
		}
		log.Printf("Incoming message from chat %d user %v: %q", c.EffectiveChat.Id, c.EffectiveSender, msg.Text)
		if msg.Text == "" {
			return nil
		}

		matches := re.FindAllStringSubmatch(msg.Text, -1)
		if len(matches) == 0 || !autoShorts {
			if len(matches) > 0 && !autoShorts {
				log.Printf("AUTO_DOWNLOAD_SHORTS disabled, ignoring shorts in message from chat %d", c.EffectiveChat.Id)
			}
			return nil
		}

		var chatID int64
		if c.EffectiveChat != nil {
			chatID = c.EffectiveChat.Id
		} else if msg.Chat.Id != 0 {
			chatID = msg.Chat.Id
		} else {
			return nil
		}

		for _, m := range matches {
			url := m[1]
			// let users know we started (helps debugging & visibility in groups)
			b.SendMessageWithContext(ctx, chatID, fmt.Sprintf("Начинаю скачивание: %s", url), nil)
			go func(chatID int64, url string) {
				// acquire semaphore slot
				semaphore <- struct{}{}
				atomic.AddInt64(&activeDownloads, 1)
				atomic.AddInt64(&totalDownloads, 1)
				log.Printf("Acquired slot: starting processing %s for chat %d (active=%d)", url, chatID, atomic.LoadInt64(&activeDownloads))
				start := time.Now()
				defer func() {
					atomic.AddInt64(&activeDownloads, -1)
					<-semaphore
					log.Printf("Released slot: finished processing %s for chat %d (active=%d, dur=%s)", url, chatID, atomic.LoadInt64(&activeDownloads), time.Since(start))
				}()

				if err := handleURL(ctx, b, chatID, url, maxFilesize); err != nil {
					atomic.AddInt64(&failedSends, 1)
					log.Printf("error processing %s: %v", url, err)
					b.SendMessageWithContext(ctx, chatID, fmt.Sprintf("Ошибка при обработке ссылки: %v", err), nil)
				} else {
					atomic.AddInt64(&successfulSends, 1)
				}
			}(chatID, url)
		}

		return nil
	}))

	// Add a command handler so bot works even with privacy mode on
	d.AddHandler(handlers.NewCommand("dl", func(b *gotgbot.Bot, c *ext.Context) error {
		msg := c.EffectiveMessage
		if msg == nil || msg.Text == "" {
			b.SendMessageWithContext(context.Background(), c.EffectiveChat.Id, "Usage: /dl <youtube_url>", nil)
			return nil
		}
		// extract url from command args (split by space)
		parts := regexp.MustCompile(`\s+`).Split(msg.Text, 2)
		if len(parts) < 2 {
			// maybe message contains url elsewhere
			matches := re.FindAllStringSubmatch(msg.Text, -1)
			if len(matches) == 0 {
				b.SendMessageWithContext(context.Background(), c.EffectiveChat.Id, "No link found. Usage: /dl <youtube_url>", nil)
				return nil
			}
			parts = append(parts, matches[0][1])
		}
		url := parts[1]
		chatID := c.EffectiveChat.Id
		go func() {
			semaphore <- struct{}{}
			atomic.AddInt64(&activeDownloads, 1)
			atomic.AddInt64(&totalDownloads, 1)
			log.Printf("/dl command: starting processing %s for chat %d (active=%d)", url, chatID, atomic.LoadInt64(&activeDownloads))
			start := time.Now()
			defer func() {
				atomic.AddInt64(&activeDownloads, -1)
				<-semaphore
				log.Printf("/dl command: finished processing %s for chat %d (active=%d, dur=%s)", url, chatID, atomic.LoadInt64(&activeDownloads), time.Since(start))
			}()
			if err := handleURL(context.Background(), b, chatID, url, maxFilesize); err != nil {
				atomic.AddInt64(&failedSends, 1)
				log.Printf("error processing %s: %v", url, err)
				b.SendMessageWithContext(context.Background(), chatID, fmt.Sprintf("Ошибка при обработке ссылки: %v", err), nil)
			} else {
				atomic.AddInt64(&successfulSends, 1)
			}
		}()
		b.SendMessageWithContext(context.Background(), chatID, "Started download", nil)
		return nil
	}))

	if err := u.StartPolling(bot, &ext.PollingOpts{EnableWebhookDeletion: true, DropPendingUpdates: true, GetUpdatesOpts: &gotgbot.GetUpdatesOpts{Timeout: 90, RequestOpts: &gotgbot.RequestOpts{Timeout: 90 * time.Second}}}); err != nil {
		log.Fatalf("failed to start polling: %v", err)
	}

	u.Idle()
}

func handleURL(ctx context.Context, bot *gotgbot.Bot, chatID int64, url, maxFilesize string) error {
	// extract video id for predictable filename
	id := extractVideoID(url)
	if id == "" {
		return fmt.Errorf("не удалось извлечь id видео из ссылки")
	}

	tmpDir, err := os.MkdirTemp("", "yt-vid-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir) // always clean up folder on exit

	log.Printf("Downloading %s (id=%s) to %s", url, id, tmpDir)
	filePath, err := downloadVideo(ctx, url, id, tmpDir, maxFilesize)
	if err != nil {
		log.Printf("download failed for %s: %v", url, err)
		return err
	}
	st, err := os.Stat(filePath)
	if err == nil {
		log.Printf("Downloaded file: %s (%d bytes)", filePath, st.Size())
	} else {
		log.Printf("Downloaded file: %s (stat failed: %v)", filePath, err)
	}

	// send video
	log.Printf("Sending video %s to chat %d", filePath, chatID)
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("failed to open file for sending: %w", err)
	}
	defer f.Close()

	videoFile := gotgbot.InputFileByReader(filepath.Base(filePath), f)
	_, err = bot.SendVideoWithContext(ctx, chatID, videoFile, &gotgbot.SendVideoOpts{Caption: "Видео из ссылки", SupportsStreaming: true})
	if err != nil {
		log.Printf("failed to send video %s: %v", filePath, err)
		return fmt.Errorf("failed to send video: %w", err)
	}
	log.Printf("Successfully sent %s to chat %d", filePath, chatID)

	// remove the file after successful send
	if err := os.Remove(filePath); err != nil {
		log.Printf("warning: failed to remove file %s: %v", filePath, err)
	} else {
		log.Printf("Removed file %s", filePath)
	}

	return nil
}

func extractVideoID(url string) string {
	// try several common YouTube URL patterns: watch?v=..., youtu.be/..., shorts/...
	re := regexp.MustCompile(`(?i)(?:v=|youtu\.be/|shorts/)([A-Za-z0-9_-]{11})`)
	m := re.FindStringSubmatch(url)
	if len(m) >= 2 {
		return m[1]
	}
	// fallback: try to parse as last path segment before query
	if u := regexp.MustCompile(`(?i)https?://[^\s?]+/([^/?&]+)`).FindStringSubmatch(url); len(u) >= 2 {
		seg := u[1]
		// if looks like 11-char id, accept it
		if len(seg) == 11 {
			return seg
		}
	}
	return ""
}

func downloadVideo(ctx context.Context, url, id, dir, maxFilesize string) (string, error) {
	// set 10 minute timeout for downloads
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	outTemplate := filepath.Join(dir, id+".%(ext)s")
	// Use -t mp4 (recode) to prefer mp4 container; allow cookies from env
	args := []string{"-t", "mp4", "--restrict-filenames", "--no-playlist", "--max-filesize", maxFilesize, "-o", outTemplate, url}

	// Support cookies via environment variables:
	// - YT_DLP_COOKIES_PATH=/path/to/cookies.txt  (preferred; mount file into container)
	// - YT_DLP_COOKIES_BROWSER=chrome|firefox      (uses browser cookies if available)
	if cp := os.Getenv("YT_DLP_COOKIES_PATH"); cp != "" {
		args = append([]string{"--cookies", cp}, args...)
	} else if cb := os.Getenv("YT_DLP_COOKIES_BROWSER"); cb != "" {
		args = append([]string{"--cookies-from-browser", cb}, args...)
	}

	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	// capture combined output for better diagnostics
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		log.Printf("yt-dlp output: %s", string(out))
	}
	if err != nil {
		so := string(out)
		// detect common cookie/auth issues and return actionable message
		if strings.Contains(so, "Sign in to confirm") || strings.Contains(so, "Use --cookies") || strings.Contains(so, "cookies-from-browser") {
			return "", fmt.Errorf("yt-dlp failed: authentication required. Export cookies and set YT_DLP_COOKIES_PATH or set YT_DLP_COOKIES_BROWSER. Original message: %s", strings.TrimSpace(so))
		}
		return "", fmt.Errorf("yt-dlp failed: %w; output: %s", err, strings.TrimSpace(so))
	}

	// expected final file name
	expected := filepath.Join(dir, id+".mp4")
	if _, err := os.Stat(expected); err == nil {
		return expected, nil
	}

	// fallback: pick any file in dir
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.IsDir() {
			return filepath.Join(dir, e.Name()), nil
		}
	}

	return "", fmt.Errorf("downloaded file not found in %s", dir)
}
