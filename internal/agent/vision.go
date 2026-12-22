package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/microsoft/agent-framework-go/message"
)

// Vision is optional because offline/replayed assistants need not spend image calls.
type Vision interface {
	VerifyVision(context.Context) error
	InspectImage(context.Context, string, []byte, string) (string, error)
}

type visionInputKey struct{}

func visionCacheKey(cfg Config, a *impl) string {
	provider := cfg.Provider
	if provider == "" {
		provider = "openai"
	}
	transport := provider
	if a.via != "" {
		transport = a.via
	}
	endpoint := limit.Endpoint(a.baseURL)
	if a.harness != "" {
		endpoint = limit.Endpoint(cfg.UpstreamEndpoint)
		if cfg.UpstreamTransport != "" {
			transport = cfg.UpstreamTransport
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{
		provider, a.harness, transport, a.model, endpoint,
	}, "\x00"))))
}

func (a *impl) visionCachePath() string {
	if a.visionCacheDir == "" {
		return ""
	}
	return filepath.Join(a.visionCacheDir, "vision-"+a.visionKey)
}

func (a *impl) visionSupported() bool {
	u, _ := url.Parse(strings.TrimSpace(a.baseURL))
	return a.vision != nil &&
		a.subscription == nil &&
		a.via != "claude-code" &&
		a.via != "opencode" &&
		!strings.EqualFold(a.harness, "opencode") &&
		(u == nil || !strings.EqualFold(u.Hostname(), "opencode.ai"))
}

func (a *impl) VisionStatus() string {
	if !a.visionSupported() {
		return "unsupported transport"
	}
	if a.visionVerified {
		return "verified"
	}
	if data, err := os.ReadFile(a.visionCachePath()); err == nil && string(data) == "verified\n" {
		return "verified"
	}
	return "unverified"
}

// VerifyVision requires a correct answer about random pixel content, so an
// endpoint that silently drops the attachment cannot pass merely by replying.
func (a *impl) VerifyVision(ctx context.Context) error {
	if !a.visionSupported() {
		return errors.New("images require a vision-capable API model; select one or turn images off")
	}
	if a.VisionStatus() == "verified" {
		a.visionVerified = true
		return nil
	}
	data, answer := visionChallenge()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, err := a.inspect(ctx, "Read the eight colored squares from left to right. Reply only with eight letters using R for red, G for green, B for blue and Y for yellow. No spaces.", data, "image/png")
	if err != nil {
		return fmt.Errorf("vision probe failed: %w (choose a vision-capable API model or turn images off)", err)
	}
	if strings.TrimSpace(out) != answer {
		return errors.New("vision probe could not verify the supplied pixels; choose a vision-capable API model or turn images off")
	}
	a.visionVerified = true
	if path := a.visionCachePath(); path != "" {
		if os.MkdirAll(filepath.Dir(path), 0700) == nil {
			_ = os.WriteFile(path, []byte("verified\n"), 0600)
		}
	}
	return nil
}

func visionChallenge() ([]byte, string) {
	palette := []color.Color{color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}, color.RGBA{B: 255, A: 255}, color.RGBA{R: 255, G: 255, A: 255}}
	im := image.NewRGBA(image.Rect(0, 0, 256, 32))
	var pattern [8]byte
	_, _ = rand.Read(pattern[:])
	var answer strings.Builder
	for i, v := range pattern {
		n := v % 4
		draw.Draw(im, image.Rect(i*32, 0, (i+1)*32, 32), image.NewUniform(palette[n]), image.Point{}, draw.Src)
		answer.WriteByte("RGBY"[n])
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, im)
	return buf.Bytes(), answer.String()
}

func (a *impl) InspectImage(ctx context.Context, prompt string, data []byte, mime string) (string, error) {
	if !a.visionVerified {
		return "", errors.New("vision has not been verified")
	}
	return a.inspect(ctx, prompt, data, mime)
}

func (a *impl) inspect(ctx context.Context, prompt string, data []byte, mime string) (string, error) {
	ctx = context.WithValue(ctx, visionInputKey{}, &message.DataContent{MediaType: mime, Data: base64.StdEncoding.EncodeToString(data)})
	return a.call(ctx, a.vision, prompt, a.effort.Summarize)
}

// VerifyVision is shared by the CLI, terminal and page run paths.
func VerifyVision(ctx context.Context, a Assistant) error {
	v, ok := a.(Vision)
	if !ok {
		return errors.New("images require a vision-capable API model; select one or turn images off")
	}
	return v.VerifyVision(ctx)
}

func InspectImage(ctx context.Context, a Assistant, prompt string, data []byte, mime string) (string, error) {
	v, ok := a.(Vision)
	if !ok {
		return "", errors.New("vision unavailable")
	}
	return v.InspectImage(ctx, prompt, data, mime)
}
