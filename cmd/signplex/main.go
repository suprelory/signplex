package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
	"signplex/internal/checkin"
	"signplex/internal/newapi"
	"signplex/internal/service"
	"signplex/internal/store"
)

const usage = `SignPlex · new-api 每日签到
signplex [--data-dir DIR] [--key-file FILE] [--json] COMMAND

  init
  site add --name NAME --url URL --timezone ZONE --cron EXPR [--allow-http]
  site list | site edit ID [--name NAME] [--url URL] [--timezone ZONE] [--cron EXPR]
  site enable ID | site disable ID
  account add --site ID --name NAME [--cron EXPR] [--token-stdin]
  account list --site ID | account edit ID [--name NAME] [--cron EXPR]
  account enable ID | account disable ID | account test ID
  account token set ID [--token-stdin]
  run --due | run --site ID | run --account ID
  history [--site ID] [--account ID] [--day YYYY-MM-DD] [--run ID]
  verify RUN_ID

SIGNPLEX_DATA_DIR 和 SIGNPLEX_KEY_FILE 可设置目录和密钥文件。`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := entry(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type options struct {
	dir, key string
	json     bool
}

func globals(args []string) (options, []string, error) {
	o := options{dir: os.Getenv("SIGNPLEX_DATA_DIR"), key: os.Getenv("SIGNPLEX_KEY_FILE")}
	var rest []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			o.json = true
		case "--data-dir", "--key-file":
			name := args[i]
			i++
			if i == len(args) || args[i] == "" {
				return o, nil, fmt.Errorf("%s 需要路径", name)
			}
			if name == "--data-dir" {
				o.dir = args[i]
			} else {
				o.key = args[i]
			}
		default:
			rest = append(rest, args[i])
		}
	}
	if o.dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return o, nil, err
		}
		o.dir = filepath.Join(d, "SignPlex")
	}
	return o, rest, nil
}
func entry(ctx context.Context, args []string, in *os.File, out, stderr io.Writer) int {
	o, args, err := globals(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, usage)
		return 0
	}
	if args[0] == "init" && len(args) != 1 {
		fmt.Fprintln(stderr, "init 不接受位置参数")
		return 2
	}
	db, err := store.Open(ctx, o.dir, o.key, args[0] == "init")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer db.DB.Close()
	level := slog.LevelWarn
	if raw := os.Getenv("SIGNPLEX_LOG_LEVEL"); raw != "" {
		if err := level.UnmarshalText([]byte(raw)); err != nil {
			fmt.Fprintln(stderr, "SIGNPLEX_LOG_LEVEL 无效")
			return 2
		}
	}
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: level}))
	app := cli{runner: checkin.Runner{Config: service.Config{Store: db}, Client: newapi.New(nil), Logger: logger}, in: in, stderr: stderr}
	value, code, err := app.dispatch(ctx, args)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = errors.New("找不到指定记录")
		}
		fmt.Fprintln(stderr, err)
		return 2
	}
	if o.json {
		err = json.NewEncoder(out).Encode(value)
	} else {
		err = display(out, value)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	return code
}

type cli struct {
	runner checkin.Runner
	in     *os.File
	stderr io.Writer
}

func flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}
func parse(f *flag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("多余的位置参数，可用 signplex help 查看用法")
	}
	return nil
}
func positive(str string) (int64, error) {
	n, err := strconv.ParseInt(str, 10, 64)
	if err != nil || n < 1 {
		return 0, errors.New("任务 ID 必须是正整数")
	}
	return n, nil
}
func selected(f *flag.FlagSet, key string, v *string) *string {
	var out *string
	f.Visit(func(x *flag.Flag) {
		if x.Name == key {
			out = v
		}
	})
	return out
}

func (c cli) token(piped bool) (string, error) {
	if piped {
		const max = 8192
		b, err := io.ReadAll(io.LimitReader(c.in, max+1))
		if err != nil {
			return "", err
		}
		if len(b) > max {
			return "", errors.New("PAT 过长")
		}
		return strings.TrimRight(string(b), "\r\n"), nil
	}
	if !term.IsTerminal(int(c.in.Fd())) {
		return "", errors.New("非交互输入请使用 --token-stdin")
	}
	fmt.Fprint(c.stderr, "输入 PAT（隐藏输入） ")
	b, err := term.ReadPassword(int(c.in.Fd()))
	fmt.Fprintln(c.stderr)
	return string(b), err
}

func (c cli) dispatch(ctx context.Context, args []string) (any, int, error) {
	w := c.runner
	switch args[0] {
	case "init":
		return "初始化完成", 0, nil
	case "site":
		v, e := c.site(ctx, args[1:])
		return v, 0, e
	case "account":
		v, e := c.account(ctx, args[1:])
		code := 0
		if t, ok := v.(checkin.AccountTest); ok && t.Status != "ready" && t.Status != "already_signed" {
			code = 1
		}
		return v, code, e
	case "run":
		f := flags("run")
		due := f.Bool("due", false, "")
		s := f.String("site", "", "")
		a := f.String("account", "", "")
		if e := parse(f, args[1:]); e != nil {
			return nil, 2, e
		}
		b, e := w.Execute(ctx, *s, *a, *due)
		code := 0
		if b.Completed < b.Total {
			code = 1
		}
		return b, code, e
	case "history":
		f := flags("history")
		s := f.String("site", "", "")
		a := f.String("account", "", "")
		day := f.String("day", "", "")
		run := f.String("run", "", "")
		if e := parse(f, args[1:]); e != nil {
			return nil, 2, e
		}
		var id int64
		var e error
		if *run != "" {
			id, e = positive(*run)
			if e != nil {
				return nil, 2, e
			}
		}
		v, e := w.History(ctx, *s, *a, *day, id)
		return v, 0, e
	case "verify":
		if len(args) != 2 {
			return nil, 2, errors.New("verify 需要任务 ID")
		}
		id, e := positive(args[1])
		if e != nil {
			return nil, 2, e
		}
		r, e := w.Verify(ctx, id)
		code := 0
		if !r.Complete() {
			code = 1
		}
		return r, code, e
	}
	return nil, 2, errors.New("未知命令，可用 signplex help 查看用法")
}

func (c cli) site(ctx context.Context, args []string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("缺少 site 子命令")
	}
	cfg := c.runner.Config
	f := flags("site")
	switch args[0] {
	case "list":
		if e := parse(f, args[1:]); e != nil {
			return nil, e
		}
		return cfg.Sites(ctx)
	case "enable", "disable":
		if len(args) != 2 {
			return nil, errors.New("需要站点 ID")
		}
		v := args[0] == "enable"
		return cfg.EditSite(ctx, args[1], service.SiteEdit{Enabled: &v})
	case "add", "edit":
		action := args[0]
		args = args[1:]
		id := ""
		if action == "edit" {
			if len(args) == 0 {
				return nil, errors.New("需要站点 ID")
			}
			id = args[0]
			args = args[1:]
		}
		name := f.String("name", "", "")
		base := f.String("url", "", "")
		zone := f.String("timezone", "", "")
		cron := f.String("cron", "0 8 * * *", "")
		allow := f.Bool("allow-http", false, "")
		if e := parse(f, args); e != nil {
			return nil, e
		}
		if action == "add" {
			return cfg.AddSite(ctx, *name, *base, *zone, *cron, *allow)
		}
		return cfg.EditSite(ctx, id, service.SiteEdit{Name: selected(f, "name", name), URL: selected(f, "url", base), Timezone: selected(f, "timezone", zone), Cron: selected(f, "cron", cron), AllowHTTP: *allow})
	}
	return nil, errors.New("未知 site 子命令")
}

func (c cli) account(ctx context.Context, args []string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("缺少 account 子命令")
	}
	cfg := c.runner.Config
	f := flags("account")
	switch args[0] {
	case "add":
		site := f.String("site", "", "")
		name := f.String("name", "", "")
		cron := f.String("cron", "", "")
		pipe := f.Bool("token-stdin", false, "")
		if e := parse(f, args[1:]); e != nil {
			return nil, e
		}
		if *site == "" || *name == "" {
			return nil, errors.New("请提供 --site 和 --name")
		}
		t, e := c.token(*pipe)
		if e != nil {
			return nil, e
		}
		return cfg.AddAccount(ctx, *site, *name, t, *cron)
	case "list":
		site := f.String("site", "", "")
		if e := parse(f, args[1:]); e != nil {
			return nil, e
		}
		if _, e := cfg.GetSite(ctx, *site); e != nil {
			return nil, e
		}
		return service.Accounts(ctx, cfg.DB, *site)
	case "test", "enable", "disable", "edit":
		if len(args) < 2 {
			return nil, errors.New("需要账号 ID")
		}
		id := args[1]
		if args[0] == "edit" {
			name := f.String("name", "", "")
			cron := f.String("cron", "", "")
			if e := parse(f, args[2:]); e != nil {
				return nil, e
			}
			return cfg.EditAccount(ctx, id, service.AccountEdit{Name: selected(f, "name", name), Override: selected(f, "cron", cron)})
		}
		if len(args) != 2 {
			return nil, errors.New("多余的位置参数")
		}
		if args[0] == "test" {
			return c.runner.TestAccount(ctx, id)
		}
		v := args[0] == "enable"
		return cfg.EditAccount(ctx, id, service.AccountEdit{Enabled: &v})
	case "token":
		if len(args) < 3 || args[1] != "set" {
			return nil, errors.New("用法 account token set ID [--token-stdin]")
		}
		pipe := f.Bool("token-stdin", false, "")
		if e := parse(f, args[3:]); e != nil {
			return nil, e
		}
		t, e := c.token(*pipe)
		if e != nil {
			return nil, e
		}
		return "凭据已更新", cfg.Rotate(ctx, args[2], t)
	}
	return nil, errors.New("未知 account 子命令")
}

func display(out io.Writer, v any) error {
	var b strings.Builder
	writeRun := func(r checkin.Run) {
		quota := "—"
		if r.Reward != nil {
			quota = strconv.FormatInt(*r.Reward, 10)
		}
		fmt.Fprintf(&b, "任务 %d  %s  站点 %s  %s (%s)  %s  %s  quota=%s", r.ID, r.Day, r.SiteID, r.AccountName, r.AccountID, r.State, r.Reason, quota)
		if r.NextTry != nil {
			fmt.Fprintf(&b, "  重试 %s", time.Unix(*r.NextTry, 0).Format(time.RFC3339))
		}
		b.WriteByte('\n')
		for _, a := range r.Attempts {
			fmt.Fprintf(&b, "  %s  %s  %s\n", time.Unix(a.Start, 0).Format(time.RFC3339), a.Step, a.Code)
		}
	}
	writeSite := func(s service.Site) {
		fmt.Fprintf(&b, "%s  %s  %s  %s  %s  enabled=%t\n", s.ID, s.Name, s.BaseURL, s.Timezone, s.Cron, s.Enabled)
	}
	writeAccount := func(a service.Account) {
		next := "—"
		if a.NextDue != nil {
			next = time.Unix(*a.NextDue, 0).Format(time.RFC3339)
		}
		fmt.Fprintf(&b, "%s  %s  enabled=%t  下次 %s\n", a.ID, a.Name, a.Enabled, next)
	}
	switch x := v.(type) {
	case string:
		fmt.Fprintln(&b, x)
	case service.Site:
		writeSite(x)
	case []service.Site:
		for _, s := range x {
			writeSite(s)
		}
	case service.Account:
		writeAccount(x)
	case []service.Account:
		for _, a := range x {
			writeAccount(a)
		}
	case checkin.Run:
		writeRun(x)
	case []checkin.Run:
		for _, r := range x {
			writeRun(r)
		}
	case checkin.AccountTest:
		fmt.Fprintf(&b, "%s  %s\n", x.AccountID, x.Status)
	case checkin.Batch:
		for _, r := range x.Accounts {
			writeRun(r)
		}
		fmt.Fprintf(&b, "完成 %d/%d，本次领取 %d 次，共 %d quota\n", x.Completed, x.Total, x.NewlySigned, x.NewQuota)
	}
	_, err := io.WriteString(out, b.String())
	return err
}
