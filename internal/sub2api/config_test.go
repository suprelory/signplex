package sub2api

import (
	"encoding/json"
	"signplex/internal/checkinrule"
	"testing"
)

func TestTypedStatusAndDotFields(t *testing.T) {
	c := Config{StatusPath: "/extra/state?on=%7bdate%7D", SubmitPath: "/extra/do", StatusRule: StatusRule{Field: "data.accounts.0.checked", Signed: json.RawMessage("1"), Unsigned: json.RawMessage("0")}, DateField: "meta.date", RewardField: "bonus.amount", StatusRewardField: "data.accounts.0.bonus"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	const day = "2026-11-28"
	if got := checkinrule.StatusPath(c.StatusPath, day); got != "/extra/state?on=2026-11-28" {
		t.Fatal(got)
	}
	parse := func(raw string) Response {
		t.Helper()
		v, err := checkinrule.Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return Response{Data: v, HTTP: 200}
	}
	for _, tc := range []struct {
		state  string
		signed bool
		code   string
	}{
		{`1.0`, true, ""}, {`0`, false, ""}, {`"1"`, false, "status_mapping"}, {`false`, false, "status_mapping"}, {`null`, false, "status_mapping"}, {`{}`, false, "status_mapping"},
	} {
		root := parse(`{"code":0,"meta":{"date":"2026-11-28"},"data":{"accounts":[{"checked":` + tc.state + `,"bonus":0}]}}`)
		s, f := c.Status(root, day, "yesterday", "tomorrow")
		if f != nil {
			if f.Code != tc.code {
				t.Fatal(f)
			}
			continue
		}
		if tc.code != "" || s.Signed != tc.signed || (s.Signed && (s.Reward == nil || *s.Reward != "0")) {
			t.Errorf("%s: %+v", tc.state, s)
		}
	}
	for _, tc := range []struct{ raw, want string }{
		{`{"code":0,"bonus":{"amount":9007199254740993}}`, "9007199254740993"},
		{`{"code":0,"bonus":{"amount":0}}`, "0"},
		{`{"code":0,"bonus":{"amount":0.0000000000000025}}`, "0.0000000000000025"},
		{`{"code":0,"bonus":{"amount":"3 积分"}}`, "3 积分"},
		{`{"code":0,"bonus":{"amount":{}}}`, ""},
		{`{"code":400,"bonus":{"amount":12}}`, ""},
	} {
		receipt := c.Receipt(parse(tc.raw), nil)
		if tc.want == "" {
			if receipt.Reward != nil {
				t.Fatal(tc.raw)
			}
			continue
		}
		if receipt.Reward == nil || *receipt.Reward != tc.want {
			t.Fatal(tc.raw, receipt)
		}
	}
	signed := parse(`{"code":0,"meta":{"date":"2026-11-27"},"data":{"accounts":[{"checked":1}]}}`)
	if _, f := c.Status(signed, day, day, day); f == nil || f.Code != "date_mismatch" {
		t.Fatal("wrong remote date accepted")
	}
	c.DateField = ""
	if _, f := c.Status(signed, day, day, "2026-11-29"); f == nil || f.Code != "date_mismatch" {
		t.Fatal("accepted today-only evidence across midnight")
	}
	for _, f := range []string{"/data/checked", "data..checked", "data.checked.", ".checked", "data. checked"} {
		c.StatusRule.Field = f
		if c.Validate() == nil {
			t.Fatalf("accepted %q", f)
		}
	}
}

func TestDeploymentRelativePathsAndConditions(t *testing.T) {
	for _, bad := range []string{"https://other.example/s", "//other.example/s", "/../s", "/%2e%2E/s", "/%252e%252e/s", "/%5csite/s", "/%2fsite/s", "/a#f", "/a?d={other}", "/a/{date}"} {
		if checkinrule.ValidatePath(bad, true) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if checkinrule.ValidatePath("/a?d={date}", false) == nil {
		t.Fatal("date accepted for POST")
	}
	for _, path := range []string{"/status", "/a/b?type=x&date={date}", "/state?today=1"} {
		if err := checkinrule.ValidatePath(path, true); err != nil {
			t.Fatal(err)
		}
	}
	c := Config{StatusPath: "/s", SubmitPath: "/p", StatusSuccess: &Rule{}, SubmitSuccess: &Rule{}, StatusRule: StatusRule{Field: "ok", Signed: json.RawMessage("1.00"), Unsigned: json.RawMessage("1e0")}}
	if c.Validate() == nil {
		t.Fatal("identical values accepted")
	}
	c.StatusRule.Unsigned = json.RawMessage(`"1"`)
	c.RewardField = "/data/reward"
	if c.Validate() == nil {
		t.Fatal("slash reward accepted")
	}
	c.RewardField = "reward"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	v, _ := checkinrule.Decode([]byte(`{"ok":"1","reward":0}`))
	if s, f := c.Status(Response{Data: v, HTTP: 200}, "day", "day", "day"); f != nil || s.Signed {
		t.Fatal(s, f)
	}
	if r := c.Receipt(Response{Data: v, HTTP: 200}, nil); r.Accepted || r.Reward == nil {
		t.Fatal(r)
	}
}
