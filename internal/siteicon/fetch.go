// Package siteicon discovers public branding for a configured site.
package siteicon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"

	"signplex/internal/outbound"
)

const maxImageBytes = 1 << 20

type Image struct {
	Type string
	Data []byte
}

type lookup struct {
	client    http.Client
	userAgent func(context.Context) (string, error)
	seen      map[string]bool
}

func Fetch(ctx context.Context, kind, baseURL string, userAgent func(context.Context) (string, error), route outbound.Route) Image {
	base, err := url.Parse(strings.TrimRight(baseURL, "/") + "/")
	if err != nil {
		return Image{}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	transport, closeIdle := iconTransports(base, route)
	defer closeIdle()
	l := lookup{
		client: http.Client{
			Transport: transport,
			Timeout:   3 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				req.Header.Del("Referer")
				if len(via) >= 4 {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
		userAgent: userAgent,
		seen:      make(map[string]bool),
	}
	if kind == "anyrouter" || kind == "agentrouter" {
		if img := l.image(ctx, base, "/logo.png"); img.Data != nil {
			return img
		}
	}
	if img := l.image(ctx, base, l.logo(ctx, base, kind)); img.Data != nil {
		return img
	}
	if page, err := l.get(ctx, base, "text/html"); err == nil {
		doc, links := pageIcons(io.LimitReader(page.Body, 512<<10), page.Request.URL)
		page.Body.Close()
		for _, link := range links {
			if img := l.image(ctx, doc, link); img.Data != nil {
				return img
			}
		}
	}
	for _, name := range []string{"favicon.ico", "logo.png", "/favicon.ico", "/logo.png"} {
		if img := l.image(ctx, base, name); img.Data != nil {
			return img
		}
	}
	return Image{}
}

func (l *lookup) get(ctx context.Context, u *url.URL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	ua, err := l.userAgent(ctx)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", accept)
	resp, err := l.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, errors.New("icon resource unavailable")
	}
	return resp, nil
}

func (l *lookup) logo(ctx context.Context, base *url.URL, kind string) string {
	if kind == "custom-http" {
		return ""
	}
	path := "api/status"
	if kind == "sub2api" {
		path = "api/v1/settings/public"
	}
	resp, err := l.get(ctx, base.JoinPath(path), "application/json")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 2<<20))
	if kind == "sub2api" {
		var settings struct {
			Code *int
			Data struct {
				SiteLogo string `json:"site_logo"`
			}
		}
		if decoder.Decode(&settings) == nil && settings.Code != nil && *settings.Code == 0 {
			return settings.Data.SiteLogo
		}
		return ""
	}
	var status struct {
		Success bool
		Data    struct{ Logo string }
	}
	if decoder.Decode(&status) != nil || !status.Success {
		return ""
	}
	return status.Data.Logo
}

func pageIcons(r io.Reader, page *url.URL) (*url.URL, []string) {
	z := html.NewTokenizer(r)
	base := page
	var icons, touch []string
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken && kind != html.EndTagToken {
			continue
		}
		tag, attrs := z.TagName()
		name := string(tag)
		if (kind == html.EndTagToken && name == "head") || (kind == html.StartTagToken && name == "body") {
			break
		}
		if kind == html.EndTagToken || (name != "link" && name != "base") {
			continue
		}
		var href, rel string
		for attrs {
			key, val, more := z.TagAttr()
			attrs = more
			switch string(key) {
			case "href":
				href = strings.TrimSpace(string(val))
			case "rel":
				rel = strings.ToLower(string(val))
			}
		}
		if href == "" {
			continue
		}
		if name == "base" {
			if u, err := page.Parse(href); base == page && err == nil {
				base = u
			}
			continue
		}
		for _, token := range strings.Fields(rel) {
			switch token {
			case "icon":
				if len(icons) < 4 {
					icons = append(icons, href)
				}
			case "apple-touch-icon", "apple-touch-icon-precomposed":
				if len(touch) < 2 {
					touch = append(touch, href)
				}
			}
		}
	}
	return base, append(icons, touch...)
}

func (l *lookup) image(ctx context.Context, base *url.URL, ref string) Image {
	ref = strings.TrimSpace(ref)
	if ref == "" || ctx.Err() != nil {
		return Image{}
	}
	u, err := base.Parse(ref)
	if err != nil {
		return Image{}
	}
	u.Fragment = ""
	key := u.String()
	if l.seen[key] {
		return Image{}
	}
	l.seen[key] = true
	var data []byte
	if u.Scheme == "data" {
		header, content, ok := strings.Cut(u.Opaque, ",")
		if !ok || !strings.HasPrefix(strings.ToLower(header), "image/") {
			return Image{}
		}
		content, err = url.PathUnescape(content)
		if err != nil {
			return Image{}
		}
		if strings.HasSuffix(strings.ToLower(header), ";base64") {
			data, err = base64.StdEncoding.DecodeString(content)
		} else {
			data = []byte(content)
		}
	} else {
		resp, e := l.get(ctx, u, "image/*")
		if e != nil {
			return Image{}
		}
		defer resp.Body.Close()
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	}
	if err != nil || len(data) == 0 || len(data) > maxImageBytes {
		return Image{}
	}
	if typ := imageType(data); typ != "" {
		return Image{typ, data}
	}
	return Image{}
}

func imageType(data []byte) string {
	typ := http.DetectContentType(data)
	switch typ {
	case "image/png", "image/jpeg", "image/gif":
		if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			return typ
		}
		return ""
	case "image/x-icon":
		if len(data) >= 6 {
			entries := int(binary.LittleEndian.Uint16(data[4:6]))
			end := 6 + 16*entries
			for i := 6; i < end && end <= len(data); i += 16 {
				size := int64(binary.LittleEndian.Uint32(data[i+8:]))
				offset := int64(binary.LittleEndian.Uint32(data[i+12:]))
				if size > 0 && offset >= int64(end) && offset+size <= int64(len(data)) {
					return typ
				}
			}
		}
		return ""
	case "image/webp":
		if len(data) >= 20 && int64(binary.LittleEndian.Uint32(data[4:8]))+8 <= int64(len(data)) {
			return typ
		}
		return ""
	case "image/bmp":
		if len(data) >= 26 {
			return typ
		}
		return ""
	}
	// SVG often arrives as generic XML or text. Only accept an SVG root.
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	for {
		token, err := decoder.Token()
		if err != nil {
			return ""
		}
		switch t := token.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return ""
			}
		case xml.StartElement:
			if t.Name.Local == "svg" && t.Name.Space == "http://www.w3.org/2000/svg" && decoder.Skip() == nil {
				return "image/svg+xml"
			}
			return ""
		}
	}
}
