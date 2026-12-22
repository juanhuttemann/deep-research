package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const (
	maxImageBytes  = 12 << 20
	maxImagePixels = 12_000_000
	maxExportDim   = 800
	maxExportBytes = 3500 << 10 // <= ~4.7 MB base64, within vision API limits
)

// CommonsImage records the permission supplied by the original file's
// Commons metadata. A model is never asked to infer a license.
type CommonsImage struct {
	Title         string            `json:"title"`
	Artist        string            `json:"artist"`
	Credit        string            `json:"credit,omitempty"`
	Source        string            `json:"source_url"`
	Asset         string            `json:"asset_url"`
	FetchedURL    string            `json:"fetched_url,omitempty"`
	License       string            `json:"license"`
	LicenseURL    string            `json:"license_url"`
	LicenseNotice string            `json:"license_notice,omitempty"`
	Modifications []string          `json:"modifications,omitempty"`
	Description   string            `json:"description,omitempty"`
	Permission    map[string]string `json:"permission_evidence"`
	Checked       time.Time         `json:"permission_checked"`
}

// FetchURL returns the bounded download URL when Wikimedia Commons provided a
// thumbnail, otherwise the original asset URL.
func (im CommonsImage) FetchURL() string {
	if im.FetchedURL != "" {
		return im.FetchedURL
	}
	return im.Asset
}

// WithModifications returns a copy of im with deduplicated modification notes.
func (im CommonsImage) WithModifications(mods ...string) CommonsImage {
	out := im
	out.Modifications = append([]string(nil), im.Modifications...)
	for _, mod := range mods {
		if mod == "" {
			continue
		}
		seen := false
		for _, prev := range out.Modifications {
			if prev == mod {
				seen = true
				break
			}
		}
		if !seen {
			out.Modifications = append(out.Modifications, mod)
		}
	}
	return out
}

// DownloadedImage holds normalized inert PNG bytes, their SHA-256 digest and
// the transformations recorded while producing them.
type DownloadedImage struct {
	Data          []byte
	Hash          string
	Modifications []string
}

type commonsInfo struct {
	URL            string
	ThumbURL       string
	DescriptionURL string
	Mime           string
	Width          int
	Height         int
	ThumbWidth     int
	ThumbHeight    int
	Metadata       map[string]struct{ Value json.RawMessage } `json:"extmetadata"`
}

type commonsPage struct {
	Title string
	Info  []commonsInfo `json:"imageinfo"`
}

type CommonsClient struct {
	client     *http.Client
	retryDelay time.Duration
}

type commonsRetryError struct{ err error }

func (e commonsRetryError) Error() string { return e.err.Error() }
func (e commonsRetryError) Unwrap() error { return e.err }

func NewCommonsClient() *CommonsClient {
	client := NewDirectClient(20 * time.Second).HTTPClient
	previous := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !commonsHost(req.URL.String(), commonsHost(via[0].URL.String(), true)) {
			return fmt.Errorf("outside Commons scope")
		}
		return previous(req, via)
	}
	return &CommonsClient{client: client, retryDelay: 750 * time.Millisecond}
}

func commonsHost(raw string, asset bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	if asset {
		// Commons imageinfo serves originals on upload.wikimedia.org and bounded
		// thumbnails on thumb.wikimedia.org.
		return strings.EqualFold(u.Hostname(), "upload.wikimedia.org") ||
			strings.EqualFold(u.Hostname(), "thumb.wikimedia.org")
	}
	return strings.EqualFold(u.Hostname(), "commons.wikimedia.org")
}

func (c *CommonsClient) get(ctx context.Context, target string, asset bool, limit int64) ([]byte, error) {
	if !commonsHost(target, asset) {
		return nil, fmt.Errorf("outside Commons scope")
	}
	hosts := []string{"commons.wikimedia.org"}
	if asset {
		hosts = []string{"upload.wikimedia.org", "thumb.wikimedia.org"}
	}
	ctx = WithRedirectScope(ctx, hosts)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "drsh/1.0 (https://github.com/juanhuttemann/deep-research)")
	res, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable {
		return nil, commonsRetryError{err: fmt.Errorf("commons HTTP %d", res.StatusCode)}
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("commons HTTP %d", res.StatusCode)
	}
	if !commonsHost(res.Request.URL.String(), asset) || res.ContentLength > limit {
		return nil, fmt.Errorf("invalid Commons response")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("commons response exceeds byte limit")
	}
	return b, err
}

func (c *CommonsClient) fetchCandidatesPages(ctx context.Context, target string) ([]commonsPage, error) {
	data, err := c.get(ctx, target, false, 2<<20)
	if err != nil {
		return nil, err
	}
	var response struct {
		Query struct{ Pages []commonsPage }
		Error *struct {
			Code string
			Info string
		}
	}
	if err = json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	if response.Error != nil {
		apiErr := fmt.Errorf("commons API error: %s", response.Error.Code)
		if response.Error.Code == "cirrussearch-too-busy-error" {
			return nil, commonsRetryError{err: apiErr}
		}
		return nil, apiErr
	}
	return response.Query.Pages, nil
}

func (c *CommonsClient) waitRetry(ctx context.Context, attempt int) error {
	if c.retryDelay <= 0 {
		return nil
	}
	t := time.NewTimer(c.retryDelay * time.Duration(attempt+1))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *CommonsClient) candidatesWithRetry(ctx context.Context, target string) ([]commonsPage, error) {
	const maxAttempts = 5
	var last error
	for attempt := range maxAttempts {
		pages, err := c.fetchCandidatesPages(ctx, target)
		if err == nil {
			return pages, nil
		}
		last = err
		var retryErr commonsRetryError
		if !errors.As(err, &retryErr) || attempt+1 == maxAttempts {
			return nil, err
		}
		if waitErr := c.waitRetry(ctx, attempt); waitErr != nil {
			return nil, waitErr
		}
	}
	return nil, last
}

// Candidates requests bounded raster thumbnail URLs and original-file
// permission metadata, either for explicit file titles from consulted pages
// or a Commons file search.
func (c *CommonsClient) Candidates(ctx context.Context, query string, titles []string) ([]CommonsImage, int, error) {
	v := url.Values{
		"action":        {"query"},
		"format":        {"json"},
		"formatversion": {"2"},
		"prop":          {"imageinfo"},
		"iiprop":        {"url|size|mime|extmetadata"},
		"iiurlwidth":    {fmt.Sprintf("%d", maxExportDim)},
		"iiurlheight":   {fmt.Sprintf("%d", maxExportDim)},
	}
	if len(titles) > 0 {
		v.Set("titles", strings.Join(titles, "|"))
	} else {
		search := strings.TrimSpace(query)
		if !strings.Contains(strings.ToLower(search), "filetype:") {
			search = "filetype:bitmap " + search
		}
		v.Set("generator", "search")
		v.Set("gsrnamespace", "6")
		v.Set("gsrsearch", search)
		v.Set("gsrlimit", "12")
	}
	target := "https://commons.wikimedia.org/w/api.php?" + v.Encode()
	pages, err := c.candidatesWithRetry(ctx, target)
	if err != nil {
		return nil, 0, err
	}
	var candidates []CommonsImage
	rejected := 0
	for _, p := range pages {
		if len(p.Info) != 1 {
			rejected++
			continue
		}
		if im, ok := licensedCommons(p); ok {
			candidates = append(candidates, im)
		} else {
			rejected++
		}
	}
	return candidates, rejected, nil
}

var byLicense = regexp.MustCompile(`^https?://creativecommons\.org/licenses/(by|by-sa)/(2\.0|2\.5|3\.0|4\.0)/?$`)

func licensedCommons(p commonsPage) (CommonsImage, bool) {
	i := p.Info[0]
	asset, fetched, ok := commonsAssetURLs(i)
	if !ok {
		return CommonsImage{}, false
	}
	ev := map[string]string{}
	for _, k := range []string{"LicenseShortName", "LicenseUrl", "UsageTerms", "Copyrighted", "Artist", "Credit", "Attribution", "AttributionRequired", "Restrictions", "ImageDescription"} {
		ev[k] = plainMetadataRaw(i.Metadata[k].Value)
	}
	name, link, notice, ok := commonsLicense(ev)
	if !ok {
		return CommonsImage{}, false
	}
	credit := ev["Attribution"]
	if credit == "" {
		credit = ev["Credit"]
	}
	var mods []string
	if fetched != "" {
		mods = append(mods, thumbModification(i))
	}
	return CommonsImage{
		Title:         strings.TrimPrefix(p.Title, "File:"),
		Artist:        ev["Artist"],
		Credit:        credit,
		Source:        i.DescriptionURL,
		Asset:         asset,
		FetchedURL:    fetched,
		License:       name,
		LicenseURL:    link,
		LicenseNotice: notice,
		Modifications: mods,
		Description:   ev["ImageDescription"],
		Permission:    ev,
		Checked:       time.Now().UTC(),
	}, true
}

func thumbModification(i commonsInfo) string {
	if i.ThumbWidth > 0 && i.ThumbHeight > 0 && i.Width > 0 && i.Height > 0 {
		return fmt.Sprintf("fetched %dx%d Commons thumbnail of %dx%d original", i.ThumbWidth, i.ThumbHeight, i.Width, i.Height)
	}
	return "fetched bounded Commons thumbnail"
}

func validCommonsBounds(i commonsInfo) bool {
	if i.Mime != "" && !allowedCommonsMime(i.Mime) {
		return false
	}
	if i.Width > 0 && i.Height > 0 && (i.Width < 100 || i.Height < 100) {
		return false
	}
	return i.ThumbWidth <= 0 || i.ThumbHeight <= 0 || (i.ThumbWidth >= 64 && i.ThumbHeight >= 64)
}

func commonsAssetURLs(i commonsInfo) (asset, fetched string, ok bool) {
	if !validCommonsBounds(i) {
		return "", "", false
	}
	asset = i.URL
	if asset == "" {
		asset = i.ThumbURL
	}
	if i.ThumbURL != "" && i.ThumbURL != asset {
		fetched = i.ThumbURL
		if !commonsHost(fetched, true) {
			return "", "", false
		}
	}
	return asset, fetched, commonsHost(asset, true) && commonsHost(i.DescriptionURL, false)
}

func commonsLicense(ev map[string]string) (name, link, notice string, ok bool) {
	if ev["Restrictions"] != "" || conflictingTerms(ev["UsageTerms"]) {
		return "", "", "", false
	}
	name, link = ev["LicenseShortName"], ev["LicenseUrl"]
	match := byLicense.FindStringSubmatch(link)
	switch {
	case len(match) > 0 && strings.EqualFold(name, "CC "+match[1]+" "+match[2]):
		if ev["Artist"] == "" || strings.EqualFold(ev["Copyrighted"], "false") {
			return "", "", "", false
		}
		notice = "Attribution required; indicate modifications"
		if strings.EqualFold(match[1], "by-sa") {
			notice = fmt.Sprintf("Attribution and ShareAlike required; indicate modifications and license adaptations under %s", name)
		}
		return name, link, notice, true
	case name == "CC0" && strings.TrimSuffix(strings.Replace(link, "http://", "https://", 1), "/") == "https://creativecommons.org/publicdomain/zero/1.0":
		return name, "https://creativecommons.org/publicdomain/zero/1.0/", "CC0 public domain dedication", true
	case name == "Public domain" && strings.EqualFold(ev["Copyrighted"], "false"):
		return name, "https://commons.wikimedia.org/wiki/Commons:Public_domain", "Public domain", true
	default:
		return "", "", "", false
	}
}

func allowedCommonsMime(mime string) bool {
	return strings.EqualFold(mime, "image/png") || strings.EqualFold(mime, "image/jpeg")
}

func plainMetadataRaw(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return plainMetadata(s)
}

func plainMetadata(s string) string {
	t := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	for kind := t.Next(); kind != html.ErrorToken; kind = t.Next() {
		if kind == html.TextToken {
			b.WriteString(string(t.Text()))
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Download decodes only bounded PNG/JPEG and produces an inert PNG along
// with a record of every transformation applied. The vision model receives the
// same bytes exported.
func (c *CommonsClient) Download(ctx context.Context, im CommonsImage) (DownloadedImage, error) {
	data, err := c.get(ctx, im.FetchURL(), true, maxImageBytes)
	if err != nil {
		return DownloadedImage{}, err
	}
	return checkedRaster(data)
}

func checkedRaster(data []byte) (DownloadedImage, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return DownloadedImage{}, fmt.Errorf("unsupported or corrupt raster")
	}
	if cfg.Width < 100 || cfg.Height < 100 || cfg.Width > maxImagePixels/cfg.Height {
		return DownloadedImage{}, fmt.Errorf("image dimensions outside bounds")
	}
	// An animated PNG may provide different content to different renderers.
	if format == "png" && isAnimatedPNG(data) {
		return DownloadedImage{}, fmt.Errorf("animated PNG")
	}
	if format == "jpeg" && !uprightJPEG(data) {
		return DownloadedImage{}, fmt.Errorf("JPEG orientation metadata requires validation")
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return DownloadedImage{}, err
	}
	if uniformImage(im) {
		return DownloadedImage{}, fmt.Errorf("blank or uniform image")
	}
	normalized, scaled, err := encodeBoundedPNG(im)
	if err != nil {
		return DownloadedImage{}, err
	}
	mods := rasterModifications(format, im, scaled)
	return DownloadedImage{
		Data:          normalized,
		Hash:          fmt.Sprintf("%x", sha256.Sum256(normalized)),
		Modifications: mods,
	}, nil
}

func rasterModifications(format string, im image.Image, scaled image.Point) []string {
	var mods []string
	if format != "png" {
		mods = append(mods, "converted JPEG to PNG")
	}
	if o, ok := im.(interface{ Opaque() bool }); ok && !o.Opaque() {
		mods = append(mods, "flattened transparency onto white")
	}
	b := im.Bounds()
	if scaled.X != b.Dx() || scaled.Y != b.Dy() {
		mods = append(mods, fmt.Sprintf("downscaled proportionally from %dx%d to %dx%d", b.Dx(), b.Dy(), scaled.X, scaled.Y))
	}
	return append(mods, "re-encoded inert PNG (stripped metadata)")
}

func encodeBoundedPNG(im image.Image) ([]byte, image.Point, error) {
	for _, dim := range []int{maxExportDim, 600} {
		scaled := fitBounds(im, dim)
		b := scaled.Bounds()
		if b.Dx() < 64 || b.Dy() < 64 {
			return nil, image.Point{}, fmt.Errorf("image dimensions outside bounds")
		}
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, scaled); err != nil {
			return nil, image.Point{}, err
		}
		if buf.Len() <= maxExportBytes {
			return buf.Bytes(), image.Pt(b.Dx(), b.Dy()), nil
		}
	}
	return nil, image.Point{}, fmt.Errorf("normalized image exceeds byte limit")
}

func flattenWhite(im image.Image) *image.RGBA {
	b := im.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), im, b.Min, draw.Over)
	return dst
}

func fitBounds(im image.Image, maxDim int) *image.RGBA {
	flat := flattenWhite(im)
	w, h := flat.Bounds().Dx(), flat.Bounds().Dy()
	if w <= maxDim && h <= maxDim {
		return flat
	}
	var nw, nh int
	if w >= h {
		nw, nh = maxDim, max(h*maxDim/w, 1)
	} else {
		nh, nw = maxDim, max(w*maxDim/h, 1)
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		y0, y1 := y*h/nh, max((y+1)*h/nh, y*h/nh+1)
		for x := range nw {
			x0, x1 := x*w/nw, max((x+1)*w/nw, x*w/nw+1)
			dst.SetRGBA(x, y, boxAverage(flat, x0, y0, x1, y1))
		}
	}
	return dst
}

func boxAverage(src *image.RGBA, x0, y0, x1, y1 int) color.RGBA {
	var sr, sg, sb, count uint32
	for sy := y0; sy < y1; sy++ {
		for sx := x0; sx < x1; sx++ {
			c := src.RGBAAt(sx, sy)
			sr += uint32(c.R)
			sg += uint32(c.G)
			sb += uint32(c.B)
			count++
		}
	}
	return color.RGBA{R: uint8(sr / count), G: uint8(sg / count), B: uint8(sb / count), A: 255}
}

func isAnimatedPNG(data []byte) bool {
	if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
		return false
	}
	for pos := 8; pos+12 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		kind := string(data[pos+4 : pos+8])
		if kind == "acTL" {
			return true
		}
		if kind == "IDAT" || kind == "IEND" || n < 0 || n > len(data)-pos-12 {
			return false
		}
		pos += 12 + n
	}
	return false
}

func uniformImage(im image.Image) bool {
	b := im.Bounds()
	r, g, bl, a := im.At(b.Min.X, b.Min.Y).RGBA()
	for y := b.Min.Y; y < b.Max.Y; y += max(b.Dy()/100, 1) {
		for x := b.Min.X; x < b.Max.X; x += max(b.Dx()/100, 1) {
			rr, gg, bb, aa := im.At(x, y).RGBA()
			if rr != r || gg != g || bb != bl || aa != a {
				return false
			}
		}
	}
	return true
}

// Some Commons photos carry a TIFF orientation tag. Reject non-upright or
// malformed EXIF rather than showing pixels differently from a normal viewer.
func uprightJPEG(data []byte) bool {
	for pos := 2; pos+4 < len(data) && data[pos] == 0xff; {
		marker := data[pos+1]
		if marker == 0xda || marker == 0xd9 {
			return true
		}
		length := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		if length < 2 || pos+2+length > len(data) {
			return false
		}
		segment := data[pos+4 : pos+2+length]
		if marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return uprightTIFF(segment[6:])
		}
		pos += 2 + length
	}
	return true
}

func uprightTIFF(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return false
	}
	if order.Uint16(data[2:4]) != 42 {
		return false
	}
	offset := int(order.Uint32(data[4:8]))
	if offset < 8 || offset > len(data)-2 {
		return false
	}
	count := int(order.Uint16(data[offset : offset+2]))
	pos := offset + 2
	if count > (len(data)-pos)/12 {
		return false
	}
	for i := range count {
		entry := data[pos+i*12 : pos+(i+1)*12]
		if order.Uint16(entry[:2]) == 0x112 {
			return order.Uint16(entry[2:4]) == 3 && order.Uint32(entry[4:8]) == 1 && order.Uint16(entry[8:10]) == 1
		}
	}
	return true
}

func conflictingTerms(terms string) bool {
	terms = strings.ToLower(terms)
	for _, term := range []string{"noncommercial", "non-commercial", "no derivatives", "no derivative", "all rights reserved", "fair use", "permission required"} {
		if strings.Contains(terms, term) {
			return true
		}
	}
	return false
}
