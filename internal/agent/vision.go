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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/microsoft/agent-framework-go/message"
	"github.com/openai/openai-go/v3"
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
	err := a.probeVision(ctx)
	if errors.Is(err, ErrVisionMisread) {
		// A model that can see still misreads a strip now and then (2 of 29
		// at low effort, measured), so one slip does not decide the run. Only
		// a misread is asked again: no other failure is a matter of luck.
		err = a.probeVision(ctx)
	}
	if err != nil {
		return err
	}
	a.visionVerified = true
	if path := a.visionCachePath(); path != "" {
		if os.MkdirAll(filepath.Dir(path), 0700) == nil {
			_ = os.WriteFile(path, []byte("verified\n"), 0600)
		}
	}
	return nil
}

// ErrVisionMisread is a probe answered in the form asked for with the wrong
// colours. Reasoning switched off does that to a model that can see, so its
// remedy is the vision effort before it is another model.
var ErrVisionMisread = errors.New("the model misread the test image")

// VisionUnasked is a probe the model never got to answer, for a reason that
// says nothing about what it can see: advice to choose another model would be
// wrong. Fix is what to do instead.
type VisionUnasked struct {
	Fix   string
	cause error
}

func (e *VisionUnasked) Error() string { return "vision probe failed: " + e.cause.Error() }
func (e *VisionUnasked) Unwrap() error { return e.cause }

// unseenFix is VisionUnasked's Fix for a failed probe call, or "" when the
// failure may be the model's. A timeout, a 403 and a 5xx may be: a slow model,
// one the key may not use, a server that crashes on image input.
func (a *impl) unseenFix(err error) string {
	if err == nil {
		return ""
	}
	if unreachable(err) {
		return "check " + a.urlEnv + " and that the server is running"
	}
	if _, ok := errors.AsType[keyRejected](err); ok {
		return "set a valid API key"
	}
	if status, _ := apiResponse(err); status == http.StatusPaymentRequired || quotaSpent(err) {
		return "add credits with the provider"
	}
	_, waiting := errors.AsType[*rateLimitWait](err)
	if o, _ := outcome(err); waiting || o == limit.RateLimited || strings.Contains(err.Error(), dailyLimitMarker) {
		return "try again later"
	}
	return ""
}

// quotaSpent reports OpenAI's way of saying that credits ran out: a 429, which
// waiting does not clear.
func quotaSpent(err error) bool {
	e, ok := errors.AsType[*openai.Error](err)
	return ok && e.Code == "insufficient_quota"
}

// probeVision asks once about a new random image.
func (a *impl) probeVision(ctx context.Context) error {
	data, want := visionChallenge()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, err := a.inspect(ctx, "Read the eight colored squares from left to right. Reply only with eight letters using R for red, G for green, B for blue and Y for yellow. No spaces.", data, "image/png")
	if errors.Is(err, ErrBudgetExceeded) {
		// The cap says nothing about what the model can see, so the advice
		// to choose another one would be wrong.
		return fmt.Errorf("vision probe stopped: %w", err)
	}
	if fix := a.unseenFix(err); fix != "" {
		return &VisionUnasked{Fix: fix, cause: err}
	}
	if err != nil {
		return fmt.Errorf("vision probe failed: %w (choose a vision-capable API model or turn images off)", err)
	}
	got := colourLetters(out)
	switch {
	case got == want:
		return nil
	case len(got) != len(want) || strings.Trim(got, "RGBY") != "":
		return errors.New("vision probe could not verify the supplied pixels; choose a vision-capable API model or turn images off")
	}
	return fmt.Errorf("vision probe failed: %w (expected %s, got %s, at %s); raise reasoning_effort.vision, and --effort if it is set, or turn images off. A model that cannot see images may also answer with a guess: choose a vision-capable API model then",
		ErrVisionMisread, want, got, a.effortLabel(a.effort.Vision))
}

// colourLetters is a probe reply without its formatting: its letters alone,
// upper-cased, so "r, g, b" is judged by the colours it names.
func colourLetters(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsLetter(r) {
			return -1
		}
		return unicode.ToUpper(r)
	}, s)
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
	return a.call(ctx, a.vision, prompt, a.effort.Vision)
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
