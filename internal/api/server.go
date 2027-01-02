package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"signplex/internal/checkin"
	"signplex/internal/customhttp"
	"signplex/internal/diagnostics"
	"signplex/internal/historycleanup"
	"signplex/internal/notification"
	"signplex/internal/service"
	"signplex/internal/sub2api"
	"signplex/internal/update"
	webui "signplex/web"
)

type server struct {
	runner  checkin.Runner
	updates *update.Checker
	system  systemInfo
}

type Options struct {
	TrustedProxies []netip.Prefix
	SecureCookie   bool
	AccessLog      *slog.Logger
}

func New(runner checkin.Runner, adminToken string) http.Handler {
	return NewWithOptions(runner, adminToken, Options{})
}

func NewWithOptions(runner checkin.Runner, adminToken string, opts Options) http.Handler {
	if runner.Batches == nil {
		// Callers without a lifetime, such as tests, keep batches until they finish.
		runner.Batches = checkin.NewBatches(context.Background())
	}
	startedAt := runner.StartedAt
	if startedAt.IsZero() {
		startedAt = runner.Now()
	}
	rawVersion := strings.TrimSpace(runner.Version)
	if rawVersion == "" {
		rawVersion = "dev"
	}
	checker := runner.UpdateChecker
	if checker == nil {
		checker = update.NewChecker(update.Options{
			Version:   rawVersion,
			StartedAt: startedAt,
			AutoCheck: false,
			Now:       runner.Now,
		})
	}
	s := server{
		runner:  runner,
		updates: checker,
		system: systemInfo{
			Version:    update.FormatDisplay(rawVersion),
			RawVersion: rawVersion,
			StartedAt:  startedAt.Unix(),
		},
	}
	a := newAccess(adminToken)
	a.trustedProxies = opts.TrustedProxies
	a.secureCookie = opts.SecureCookie
	r := chi.NewRouter()
	r.Use(requestMiddleware(runner.Logger, opts.AccessLog), a.guardHost, http.NewCrossOriginProtection().Handler)
	r.Get("/healthz", health)
	r.Get("/readyz", s.ready)
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/session", a.session)
		r.Post("/session", a.login)
		r.Delete("/session", a.logout)
		r.Post("/session/activity", a.activity)
		r.Group(func(r chi.Router) {
			r.Use(a.require)
			r.Post("/schedule/preview", s.previewSchedule)
			r.Get("/overview", s.overview)
			r.Get("/system/update", s.systemUpdate)
			r.Post("/system/update/check", s.checkSystemUpdate)
			r.Get("/proxies", s.proxies)
			r.Post("/proxies", s.saveProxy)
			r.Post("/proxies/test", s.testProxy)
			r.Post("/proxies/{proxy}/location/refresh", s.proxyLocationHandler())
			r.Put("/proxies/{proxy}", s.saveProxy)
			r.Delete("/proxies/{proxy}", s.deleteProxy)
			r.Get("/settings", s.settings)
			r.Put("/settings", s.updateSettings)
			r.Get("/settings/history-cleanup", s.historyCleanupSettings)
			r.Put("/settings/history-cleanup", s.saveHistoryCleanupSettings)
			r.Get("/notification-channels", s.notificationChannels)
			r.Post("/notification-channels", s.saveNotificationChannel)
			r.Patch("/notification-channels/{channel}", s.saveNotificationChannel)
			r.Delete("/notification-channels/{channel}", s.deleteNotificationChannel)
			r.Post("/notification-channels/{channel}/test", s.testNotificationChannel)
			r.Get("/notification-deliveries", s.notificationDeliveries)
			r.Post("/notification-deliveries/batch-delete", s.deleteNotificationDeliveries)
			r.Get("/notification-deliveries/{delivery}", s.notificationDelivery)
			r.Delete("/notification-deliveries/{delivery}", s.deleteNotificationDelivery)
			r.Post("/notification-deliveries/{delivery}/retry", s.retryNotificationDelivery)
			r.Route("/verification-platforms", func(r chi.Router) {
				r.Get("/", s.verificationPlatforms)
				r.Post("/", s.updateVerificationPlatform)
				r.Post("/preview", s.previewVerificationPlatform)
				r.Patch("/{provider}", s.updateVerificationPlatform)
				r.Delete("/{provider}", s.deleteVerificationPlatform)
				r.Post("/{provider}/move", s.moveVerificationPlatform)
				r.Delete("/{provider}/credential", s.clearVerificationKey)
				r.Post("/{provider}/balance/refresh", s.refreshVerificationBalance)
				r.Post("/{provider}/test", s.testVerificationPlatform)
			})
			r.Route("/sites", func(r chi.Router) {
				r.Get("/", s.sites)
				r.Post("/", s.createSite)
				r.Patch("/{site}", s.editSite)
				r.Delete("/{site}", s.deleteSite)
				r.Get("/{site}/icon", s.siteIconHandler())
				r.Post("/{site}/runs", s.run)
				r.Route("/{site}/accounts", func(r chi.Router) {
					r.Get("/", s.accounts)
					r.Post("/", s.createAccount)
					r.Route("/{account}", func(r chi.Router) {
						r.Use(s.accountScope)
						r.Patch("/", s.editAccount)
						r.Delete("/", s.deleteAccount)
						r.Put("/credential", s.rotate)
						r.Get("/balance", s.accountBalance)
						r.Post("/test", s.test)
						r.Post("/runs", s.run)
					})
				})
			})
			r.Get("/runs", s.history)
			r.Post("/runs/cleanup/preview", s.previewHistoryCleanup)
			r.Post("/runs/cleanup", s.startHistoryCleanup)
			r.Get("/runs/cleanup/{job}", s.historyCleanupJob)
			r.Get("/runs/batches/{batch}", s.batch)
			r.Get("/runs/{run}", s.detail)
			r.Post("/runs/{run}/verify", s.verify)
			r.Post("/runs/{run}/retry", s.retry)
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "接口不存在") })
	})
	files := compressedFiles(webui.Assets())
	serveWeb := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		if workspacePage(r.URL.Path) {
			// Serve the same embedded entry as / without redirecting the browser.
			r = r.Clone(r.Context())
			r.URL.Path, r.URL.RawPath = "/", ""
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}
	r.Get("/*", serveWeb)
	r.Head("/*", serveWeb)
	return r
}

// Limit the SPA fallback to workspace routes so missing files and APIs stay 404s.
func workspacePage(path string) bool {
	path = strings.TrimSuffix(path, "/")
	switch path {
	case "/sites", "/accounts", "/schedule", "/runs", "/settings",
		"/settings/network", "/settings/cleanup", "/settings/verification", "/settings/notifications":
		return true
	}
	id, ok := strings.CutPrefix(path, "/sites/")
	return ok && id != "" && !strings.ContainsAny(id, "./\\")
}

func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, message string) {
	jsonResponse(w, status, map[string]string{"error": message})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "请使用 JSON 请求")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "请求内容无效或过长")
		return false
	}
	return true
}

func (s server) result(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err == nil {
		jsonResponse(w, status, v)
		return
	}
	var dbErr *sqlite.Error
	var invalid service.InvalidInput
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, 404, "找不到指定的资源")
	case errors.Is(err, checkin.ErrSiteDisabled), errors.Is(err, checkin.ErrAccountDisabled), errors.Is(err, service.ErrSiteHasAccounts), errors.Is(err, service.ErrDeletionBusy),
		errors.Is(err, service.ErrProxyInUse), errors.Is(err, service.ErrProxyChanged), errors.Is(err, service.ErrProxyName),
		errors.Is(err, service.ErrPlatformDisabled), errors.Is(err, service.ErrPlatformChanged),
		errors.Is(err, notification.ErrChanged), errors.Is(err, notification.ErrRetry), errors.Is(err, notification.ErrDeliveryActive),
		errors.Is(err, historycleanup.ErrBusy), errors.Is(err, historycleanup.ErrChanged), errors.Is(err, historycleanup.ErrPreviewExpired):
		fail(w, 409, err.Error())
	case errors.As(err, &dbErr) && dbErr.Code() == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
		fail(w, 400, "引用的配置不存在，请刷新后重新选择")
	case errors.As(err, &dbErr) && dbErr.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE:
		fail(w, 409, "站点地址、站内账号名或令牌已存在")
	case errors.As(err, &invalid):
		fail(w, 400, invalid.Error())
	default:
		if s.runner.Logger != nil && r.Context().Err() == nil {
			s.runner.Logger.ErrorContext(r.Context(), "management operation failed",
				"request_id", w.Header().Get("X-Request-ID"), "method", requestMethod(r),
				"route", requestRoute(r), "http_status", http.StatusInternalServerError, diagnostics.Error(err))
		}
		internalFailure(w)
	}
}

func siteID(r *http.Request) string    { return chi.URLParam(r, "site") }
func accountID(r *http.Request) string { return chi.URLParam(r, "account") }

func (s server) requestRunner(w http.ResponseWriter) checkin.Runner {
	runner := s.runner
	if runner.Logger != nil {
		runner.Logger = runner.Logger.With("request_id", w.Header().Get("X-Request-ID"))
	}
	return runner
}

// An omitted reference leaves the selection alone; null and "" reset it.
type proxyReference struct{ value *string }

func (p *proxyReference) UnmarshalJSON(raw []byte) error {
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return err
	}
	p.value = &id
	return nil
}

func (s server) proxies(w http.ResponseWriter, r *http.Request) {
	proxies, err := service.Proxies(r.Context(), s.runner.Reader())
	s.result(w, r, http.StatusOK, proxies, err)
}

func (s server) saveProxy(w http.ResponseWriter, r *http.Request) {
	var input service.ProxyInput
	if !decode(w, r, &input) {
		return
	}
	id := chi.URLParam(r, "proxy")
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	proxy, err := s.runner.SaveProxy(r.Context(), id, input)
	s.result(w, r, status, proxy, err)
}

func (s server) deleteProxy(w http.ResponseWriter, r *http.Request) {
	if err := s.runner.DeleteProxy(r.Context(), chi.URLParam(r, "proxy")); err != nil {
		s.result(w, r, http.StatusNoContent, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s server) testProxy(w http.ResponseWriter, r *http.Request) {
	var input service.ProxyTestInput
	if !decode(w, r, &input) {
		return
	}
	v, err := s.runner.TestProxy(r.Context(), input)
	s.result(w, r, http.StatusOK, v, err)
}

func (s server) proxyLocationHandler() http.HandlerFunc {
	locator := service.NewProxyLocator(s.runner.Config)
	return func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Revision int  `json:"revision"`
			Force    bool `json:"force"`
		}
		if !decode(w, r, &b) {
			return
		}
		v, err := locator.Refresh(r.Context(), chi.URLParam(r, "proxy"), b.Revision, b.Force)
		s.result(w, r, http.StatusOK, v, err)
	}
}

type settings struct {
	UserAgent string `json:"user_agent"`
}

func (s server) settings(w http.ResponseWriter, r *http.Request) {
	value, err := s.runner.UserAgent(r.Context())
	s.result(w, r, http.StatusOK, settings{UserAgent: value}, err)
}

func (s server) updateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UserAgent *string `json:"user_agent"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.UserAgent == nil {
		fail(w, http.StatusBadRequest, "请提供 user_agent 字段")
		return
	}
	value, err := s.runner.SetUserAgent(r.Context(), *body.UserAgent)
	s.result(w, r, http.StatusOK, settings{UserAgent: value}, err)
}

func (s server) sites(w http.ResponseWriter, r *http.Request) {
	v, e := service.Sites(r.Context(), s.runner.Reader())
	s.result(w, r, 200, v, e)
}

func (s server) createSite(w http.ResponseWriter, r *http.Request) {
	var b struct {
		CustomHTTP         *customhttp.Config `json:"custom_http"`
		Kind               string             `json:"kind"`
		Sub2API            *sub2api.Config    `json:"sub2api"`
		Name               string             `json:"name"`
		URL                string             `json:"base_url"`
		Zone               string             `json:"timezone"`
		Cron               string             `json:"default_cron"`
		RandomDelayMinutes int                `json:"random_delay_minutes"`
		ProxyID            string             `json:"proxy_id"`
		AllowHTTP          bool               `json:"allow_http"`
	}
	if !decode(w, r, &b) {
		return
	}
	v, e := s.runner.CreateSite(r.Context(), service.Site{Kind: b.Kind, Sub2API: b.Sub2API, CustomHTTP: b.CustomHTTP, Name: b.Name, BaseURL: b.URL, Timezone: b.Zone, Cron: b.Cron, RandomDelayMinutes: b.RandomDelayMinutes, ProxyID: b.ProxyID}, b.AllowHTTP)
	s.result(w, r, 201, v, e)
}

func (s server) editSite(w http.ResponseWriter, r *http.Request) {
	var b struct {
		CustomHTTP         *customhttp.Config `json:"custom_http"`
		Kind               *string            `json:"kind"`
		Sub2API            *sub2api.Config    `json:"sub2api"`
		Name               *string            `json:"name"`
		URL                *string            `json:"base_url"`
		Zone               *string            `json:"timezone"`
		Cron               *string            `json:"default_cron"`
		RandomDelayMinutes *int               `json:"random_delay_minutes"`
		ProxyID            proxyReference     `json:"proxy_id"`
		Enabled            *bool              `json:"enabled"`
		AllowHTTP          bool               `json:"allow_http"`
	}
	if !decode(w, r, &b) {
		return
	}
	v, e := s.runner.EditSite(r.Context(), siteID(r), service.SiteEdit{
		Kind: b.Kind, Sub2API: b.Sub2API, CustomHTTP: b.CustomHTTP,
		Name: b.Name, URL: b.URL, Timezone: b.Zone, Cron: b.Cron, RandomDelayMinutes: b.RandomDelayMinutes,
		Enabled: b.Enabled, AllowHTTP: b.AllowHTTP, ProxyID: b.ProxyID.value,
	})
	s.result(w, r, 200, v, e)
}

func (s server) accounts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := siteID(r)
	var accounts []service.Account
	err := s.runner.Read(ctx, func(tx *sql.Tx) error {
		if _, err := service.SiteByID(ctx, tx, id); err != nil {
			return err
		}
		var err error
		accounts, err = service.Accounts(ctx, tx, id)
		return err
	})
	s.result(w, r, 200, accounts, err)
}

func (s server) deleteSite(w http.ResponseWriter, r *http.Request) {
	if err := s.runner.DeleteSite(r.Context(), siteID(r)); err != nil {
		s.result(w, r, http.StatusNoContent, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	if err := s.runner.DeleteAccount(r.Context(), siteID(r), accountID(r)); err != nil {
		s.result(w, r, http.StatusNoContent, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Accept decimal strings so browser clients can round-trip int64 IDs exactly.
func parseRemoteUserID(raw json.RawMessage) (int64, error) {
	if raw == nil || string(raw) == "null" {
		return 0, nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		if id, err := n.Int64(); err == nil && id > 0 {
			return id, nil
		}
	}
	return 0, service.InvalidInput("站点用户 ID 必须是 1 至 9223372036854775807 之间的整数")
}

type credentialsInput struct {
	CustomCredentials map[string]string `json:"custom_credentials"`
	Username          *string           `json:"username"`
	Password          *string           `json:"password"`
	Token             *string           `json:"token"`
	AccessToken       *string           `json:"access_token"`
	AuthToken         *string           `json:"auth_token"`
	Refresh           *string           `json:"refresh_token"`
	Expires           json.RawMessage   `json:"token_expires_at"`
}

func (b credentialsInput) tokens() (service.AccountTokens, error) {
	var t service.AccountTokens
	if b.CustomCredentials != nil {
		if b.Username != nil || b.Password != nil || b.Token != nil || b.AccessToken != nil || b.AuthToken != nil || b.Refresh != nil || b.Expires != nil {
			return t, service.InvalidInput("custom_credentials 不能与其他类型凭据混用")
		}
		t.CustomCredentials = b.CustomCredentials
		return t, nil
	}
	if b.AccessToken != nil {
		if b.Token != nil {
			return t, service.InvalidInput("access_token 与 token 不能同时填写")
		}
		t.AccessToken = b.AccessToken
	}

	if b.Username != nil || b.Password != nil {
		if b.Token != nil || b.AccessToken != nil || b.AuthToken != nil || b.Refresh != nil || b.Expires != nil {
			return t, service.InvalidInput("用户名和密码不能与其他类型凭据混用")
		}
		t.Username, t.Password = b.Username, b.Password
		return t, nil
	}
	if b.Token != nil {
		t.Token = *b.Token
	}
	if b.AuthToken != nil {
		t.AuthToken = *b.AuthToken
	}
	if b.Refresh != nil {
		t.Refresh = *b.Refresh
	}
	if b.Expires != nil && string(b.Expires) != "null" {
		var n json.Number
		if err := json.Unmarshal(b.Expires, &n); err != nil {
			return t, service.InvalidInput("token_expires_at 应为 Unix 毫秒时间戳")
		}
		ms, err := n.Int64()
		if err != nil {
			return t, service.InvalidInput("token_expires_at 应为 Unix 毫秒整数")
		}
		t.ExpiresAt = &ms
	}
	return t, nil
}

func (s server) createAccount(w http.ResponseWriter, r *http.Request) {
	var b struct {
		credentialsInput
		Name         string          `json:"name"`
		Cron         string          `json:"cron_override"`
		RemoteUserID json.RawMessage `json:"remote_user_id"`
		ProxyID      string          `json:"proxy_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	id, err := parseRemoteUserID(b.RemoteUserID)
	if err != nil {
		s.result(w, r, 201, nil, err)
		return
	}
	tokens, err := b.tokens()
	if err != nil {
		s.result(w, r, 201, nil, err)
		return
	}
	v, e := s.runner.CreateAccount(r.Context(), siteID(r), b.Name, b.Cron, id, b.ProxyID, tokens)
	s.result(w, r, 201, v, e)
}

type scopedAccountKey struct{}

// Account ownership is immutable. Check both path IDs before every nested operation.
func (s server) accountScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		account, e := service.AccountInSite(r.Context(), s.runner.Reader(), siteID(r), accountID(r))
		if e != nil {
			s.result(w, r, 200, nil, e)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), scopedAccountKey{}, account)))
	})
}

func (s server) accountBalance(w http.ResponseWriter, r *http.Request) {
	b, err := service.CachedBalance(r.Context(), s.runner.Reader(), r.Context().Value(scopedAccountKey{}).(service.Account))
	s.result(w, r, http.StatusOK, b, err)
}

func (s server) editAccount(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name         *string         `json:"name"`
		Cron         *string         `json:"cron_override"`
		Enabled      *bool           `json:"enabled"`
		RemoteUserID json.RawMessage `json:"remote_user_id"`
		ProxyID      proxyReference  `json:"proxy_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	edit := service.AccountEdit{Name: b.Name, Override: b.Cron, Enabled: b.Enabled, ProxyID: b.ProxyID.value}
	if b.RemoteUserID != nil {
		id, err := parseRemoteUserID(b.RemoteUserID)
		if err != nil {
			s.result(w, r, 200, nil, err)
			return
		}
		edit.RemoteUserID = &id
	}
	v, e := s.runner.EditAccount(r.Context(), accountID(r), edit)
	s.result(w, r, 200, v, e)
}

func (s server) rotate(w http.ResponseWriter, r *http.Request) {
	var b struct {
		credentialsInput
		RemoteUserID json.RawMessage `json:"remote_user_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	tokens, e := b.tokens()
	if e == nil && b.RemoteUserID != nil {
		var id int64
		id, e = parseRemoteUserID(b.RemoteUserID)
		tokens.RemoteUserID = &id
	}
	if e == nil {
		e = s.runner.SetCredentials(r.Context(), accountID(r), tokens)
	}
	s.result(w, r, 200, struct{}{}, e)
}

func (s server) test(w http.ResponseWriter, r *http.Request) {
	v, e := s.requestRunner(w).TestAccount(r.Context(), accountID(r))
	s.result(w, r, 200, v, e)
}

// run starts a manual batch and returns before the accounts are processed.
// Closing the page or a proxy timeout no longer stops the remaining accounts.
func (s server) run(w http.ResponseWriter, r *http.Request) {
	site, account := siteID(r), accountID(r)
	if account != "" {
		site = ""
	}
	v, e := s.requestRunner(w).Start(r.Context(), site, account)
	s.result(w, r, http.StatusAccepted, v, e)
}

func (s server) batch(w http.ResponseWriter, r *http.Request) {
	v, e := s.runner.BatchStatus(r.Context(), chi.URLParam(r, "batch"))
	s.result(w, r, http.StatusOK, v, e)
}

func (s server) history(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	offset := 0
	var err error
	if q.Has("offset") {
		offset, err = strconv.Atoi(q.Get("offset"))
		if err != nil || offset < 0 {
			fail(w, 400, "分页起点无效")
			return
		}
	}
	size := 30
	if q.Has("limit") {
		size, err = strconv.Atoi(q.Get("limit"))
		if err != nil || size < 1 || size > 100 {
			fail(w, 400, "每页条数应为 1 至 100 的整数")
			return
		}
	}
	filter := checkin.HistoryFilter{SiteID: q.Get("site_id"), AccountID: q.Get("account_id"), Day: q.Get("day"), State: q.Get("state")}
	page, err := s.runner.HistoryPage(r.Context(), filter, size, offset)
	s.result(w, r, 200, page, err)
}

func runID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, e := strconv.ParseInt(chi.URLParam(r, "run"), 10, 64)
	if e != nil || id < 1 {
		fail(w, 400, "任务 ID 必须是正整数")
		return 0, false
	}
	return id, true
}

func (s server) detail(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	v, e := s.runner.History(r.Context(), "", "", "", id)
	if e != nil {
		s.result(w, r, 200, nil, e)
		return
	}
	jsonResponse(w, 200, v[0])
}

func (s server) verify(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	v, e := s.requestRunner(w).Verify(r.Context(), id)
	s.result(w, r, 200, v, e)
}

func (s server) retry(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	v, e := s.requestRunner(w).Retry(r.Context(), id)
	s.result(w, r, 200, v, e)
}
