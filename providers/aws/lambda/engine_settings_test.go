package lambda

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// settingsEngine is a codeEngine whose invocation also returns the settings it
// ran with.
type settingsEngine struct{ *codeEngine }

func (e settingsEngine) Invoke(ctx context.Context, name string, event []byte) (config.FunctionResult, error) {
	s, _ := config.FunctionSettingsFrom(ctx)
	res, err := e.codeEngine.Invoke(ctx, name, event)
	res.Payload = fmt.Appendf(res.Payload, " %s %s %s %d", s.Env["STAGE"], s.Handler, s.Runtime, s.Timeout)

	return res, err
}

func newSettingsMock(t *testing.T, settled bool) (*Mock, *config.FakeClock) {
	t.Helper()

	m, fc := newEngineSettleMock(settingsEngine{newCodeEngine()}, settled)

	_, err := m.CreateFunction(context.Background(), driver.FunctionConfig{
		Name: "real-fn", Runtime: "python3.12", Handler: "app.one", Role: "arn:aws:iam::123456789012:role/r",
		Code: []byte("v1"), Environment: map[string]string{"STAGE": "one"},
	})
	if err != nil {
		t.Fatal(err)
	}

	fc.Advance(2 * time.Second)

	return m, fc
}

func updateReal(t *testing.T, m *Mock, cfg driver.FunctionConfig) {
	t.Helper()

	if _, err := m.UpdateFunction(context.Background(), "real-fn", cfg); err != nil {
		t.Fatal(err)
	}
}

func assertRan(t *testing.T, m *Mock, qualifier, want string) {
	t.Helper()

	if got := invokedCode(t, m, qualifier); got != want {
		t.Errorf("invoke %q ran %q, want %q", qualifier, got, want)
	}
}

// configTwo changes every setting the engine runs a function with.
func configTwo() driver.FunctionConfig {
	return driver.FunctionConfig{
		Environment: map[string]string{"STAGE": "two"}, Handler: "app.two", Runtime: "python3.13", Timeout: 9,
	}
}

func TestConfigurationUpdateReachesEngine(t *testing.T) {
	m, _ := newSettingsMock(t, false)
	assertRan(t, m, "", "v1 one app.one python3.12 3")

	updateReal(t, m, configTwo())
	assertRan(t, m, "", "v1 two app.two python3.13 9")
}

func TestPublishedVersionKeepsItsSettings(t *testing.T) {
	ctx := context.Background()
	m, _ := newSettingsMock(t, false)

	if _, err := m.PublishVersion(ctx, "real-fn", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateAlias(ctx, driver.AliasConfig{FunctionName: "real-fn", Name: "live", FunctionVersion: "1"}); err != nil {
		t.Fatal(err)
	}

	updateReal(t, m, configTwo())
	assertRan(t, m, "1", "v1 one app.one python3.12 3")
	assertRan(t, m, "live", "v1 one app.one python3.12 3")
	assertRan(t, m, latestVersion, "v1 two app.two python3.13 9")

	// The engine only has the new code from here on, so the version runs it
	// with the handler and runtime that belong to it.
	updateReal(t, m, driver.FunctionConfig{Code: []byte("v2")})
	assertRan(t, m, "1", "v2 one app.two python3.13 3")
}

func TestConfigurationUpdateInProgressKeepsOldSettings(t *testing.T) {
	m, fc := newSettingsMock(t, true)

	updateReal(t, m, configTwo())
	assertRan(t, m, "", "v1 one app.one python3.12 3")

	fc.Advance(2 * time.Second)
	assertRan(t, m, "", "v1 two app.two python3.13 9")
}
