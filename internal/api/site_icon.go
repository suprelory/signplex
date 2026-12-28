package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/sync/singleflight"

	"signplex/internal/service"
	"signplex/internal/siteicon"
)

func (s server) siteIconHandler() http.HandlerFunc {
	var loads singleflight.Group
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		site, err := service.SiteByID(ctx, s.runner.Reader(), siteID(r))
		if err != nil {
			s.result(w, r, http.StatusOK, nil, err)
			return
		}
		key := site.ID + "\n" + site.BaseURL + "\n" + site.Kind + "\n" + site.ProxyID + "\n" + strconv.Itoa(site.ProxyRevision)
		result := loads.DoChan(key, func() (any, error) {
			// Other viewers can finish the same bounded fetch if the first one leaves.
			shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			return s.loadIcon(shared, site)
		})
		select {
		case <-ctx.Done():
			return
		case res := <-result:
			if res.Err != nil {
				s.result(w, r, http.StatusOK, nil, res.Err)
				return
			}
			img := res.Val.(siteicon.Image)
			w.Header().Set("Cache-Control", "private, max-age=300")
			w.Header().Add("Vary", "Cookie")
			if img.Data == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// An SVG opened directly must remain an isolated image document.
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			w.Header().Set("Content-Type", img.Type)
			_, _ = w.Write(img.Data)
		}
	}
}

func (s server) cachedIcon(ctx context.Context, site service.Site) (img siteicon.Image, refreshAt int64, err error) {
	err = s.runner.Reader().QueryRowContext(ctx, `SELECT i.content_type,i.image,i.refresh_at FROM site_icons i
		JOIN sites s ON s.id=i.site_id AND s.base_url=i.base_url WHERE s.id=? AND s.base_url=?`,
		site.ID, site.BaseURL).Scan(&img.Type, &img.Data, &refreshAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

func (s server) loadIcon(ctx context.Context, site service.Site) (siteicon.Image, error) {
	img, refreshAt, err := s.cachedIcon(ctx, site)
	now := s.runner.Now()
	if err != nil || refreshAt > now.Unix() {
		return img, err
	}
	ttl := 15 * time.Minute
	if route, e := s.runner.ProxyRoute(ctx, site.ProxyID); e == nil {
		defer route.Close()
		if updated := siteicon.Fetch(ctx, site.Kind, site.BaseURL, s.runner.UserAgent, route); updated.Data != nil {
			img = updated
			ttl = 24 * time.Hour
		}
	}
	// Save only for the address we fetched. A concurrent refresh may already have won.
	result, err := s.runner.DB.ExecContext(ctx, `INSERT INTO site_icons(site_id,base_url,content_type,image,refresh_at)
		SELECT id,base_url,?,?,? FROM sites WHERE id=? AND base_url=? AND kind=? AND COALESCE(proxy_id,'')=?
			AND COALESCE((SELECT revision FROM proxies WHERE id=sites.proxy_id),0)=?
		ON CONFLICT(site_id) DO UPDATE SET base_url=excluded.base_url,content_type=excluded.content_type,
		image=excluded.image,refresh_at=excluded.refresh_at
		WHERE site_icons.base_url<>excluded.base_url OR site_icons.refresh_at<=?
		   OR (site_icons.image IS NULL AND excluded.image IS NOT NULL)`,
		img.Type, img.Data, now.Add(ttl).Unix(), site.ID, site.BaseURL, site.Kind, site.ProxyID, site.ProxyRevision, now.Unix())
	if err != nil {
		return siteicon.Image{}, err
	}
	changed, err := result.RowsAffected()
	if err == nil && changed == 0 {
		img, _, err = s.cachedIcon(ctx, site)
	}
	return img, err
}
