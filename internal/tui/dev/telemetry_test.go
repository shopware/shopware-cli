package dev

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/tracking"
)

// TestMain disables telemetry for the whole package: tests drive Model.Update
// through real tracking call sites, and no test run should emit usage events.
func TestMain(m *testing.M) {
	if err := os.Setenv("DO_NOT_TRACK", "1"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestInstallTagsOnlyIncludesMadeChoices(t *testing.T) {
	tel := newTelemetryState(true)

	w := installWizard{
		CredentialStep: newInstallCredentialStep(),
		step:           installStepLanguage,
	}
	tags := tel.installTags("cancelled", w)

	assert.Equal(t, "cancelled", tags["result"])
	assert.NotContains(t, tags, "language")
	assert.NotContains(t, tags, "currency")
	assert.NotContains(t, tags, "custom_credentials")
	assert.NotContains(t, tags, "duration_ms")
}

func TestInstallTagsNeverContainCredentialValues(t *testing.T) {
	tel := newTelemetryState(true)
	tel.beginInstall()

	w := installWizard{
		CredentialStep: newInstallCredentialStep(),
		step:           installStepCredentials,
		language:       "de-DE",
		currency:       "EUR",
	}
	w.SetUsername("hidden-admin-name")
	w.SetPassword("super-secret-password")
	tags := tel.installTags("success", w)

	assert.Equal(t, "de-DE", tags["language"])
	assert.Equal(t, "EUR", tags["currency"])
	assert.Equal(t, "true", tags["custom_credentials"])
	assert.Contains(t, tags, "duration_ms")
	for _, v := range tags {
		assert.NotContains(t, v, "hidden-admin-name")
		assert.NotContains(t, v, "super-secret-password")
	}
}

func TestInstallTagsDefaultCredentials(t *testing.T) {
	w := installWizard{
		CredentialStep: newInstallCredentialStep(),
		step:           installStepCredentials,
	}
	w.SetUsername("admin")
	w.SetPassword("shopware")

	tags := (*telemetryState)(nil).installTags("failure", w)
	assert.Equal(t, "false", tags["custom_credentials"])
}

func TestMigrationWizardTagsCancelledOnWelcome(t *testing.T) {
	sg := migrationWizard{
		step:        migrationStepWelcome,
		phpVersions: []string{"8.2"},
	}
	tags := migrationWizardTags("cancelled", sg)

	assert.Equal(t, "cancelled", tags["result"])
	assert.Equal(t, "welcome", tags["abandoned_at"])
	assert.NotContains(t, tags, "duration_ms")
	assert.NotContains(t, tags, "php_version")
}

func TestMigrationWizardTagsCompleted(t *testing.T) {
	sg := migrationWizard{
		step:                  migrationStepDone,
		phpVersions:           []string{"8.2", "8.3"},
		phpCursor:             1,
		startedAt:             time.Now().Add(-2 * time.Second),
		deploymentHelperAdded: true,
	}
	tags := migrationWizardTags("completed", sg)

	assert.Equal(t, "completed", tags["result"])
	assert.Equal(t, "8.3", tags["php_version"])
	assert.Equal(t, "true", tags["deployment_helper_added"])
	assert.Contains(t, tags, "duration_ms")
	assert.NotContains(t, tags, "abandoned_at")
}

func TestWatcherEndTagsFireOncePerRun(t *testing.T) {
	tel := newTelemetryState(true)
	tel.watcherStarted(watcherAdmin, false)

	tags, ok := tel.watcherEndTags(watcherAdmin, "user_stopped")
	assert.True(t, ok)
	assert.Equal(t, "admin", tags["watcher"])
	assert.Equal(t, "user_stopped", tags["result"])
	assert.Contains(t, tags, "duration_ms")

	// A trailing logDoneMsg for the same run must not produce a second event.
	_, ok = tel.watcherEndTags(watcherAdmin, "crashed")
	assert.False(t, ok)
}

func TestWatcherEndTagsWithoutStart(t *testing.T) {
	tel := newTelemetryState(false)
	_, ok := tel.watcherEndTags(watcherStorefront, "crashed")
	assert.False(t, ok)

	var nilTel *telemetryState
	_, ok = nilTel.watcherEndTags(watcherAdmin, "crashed")
	assert.False(t, ok)
}

func TestSessionTagsSentOnce(t *testing.T) {
	tel := newTelemetryState(true)
	tel.markTab(tabConfig)
	tel.markTab(tabInstance)
	tel.countAction()
	tel.watcherStarted(watcherStorefront, false)
	tel.setExitChoice("keep_running")

	tags, ok := tel.sessionTags()
	assert.True(t, ok)
	assert.Equal(t, "docker", tags["executor"])
	assert.Equal(t, "config,instance,overview", tags["tabs_visited"])
	assert.Equal(t, "1", tags["actions"])
	assert.Equal(t, "storefront", tags["watchers_used"])
	assert.Equal(t, "keep_running", tags["result"])

	_, ok = tel.sessionTags()
	assert.False(t, ok)
}

func TestSessionStartTagsSentOnce(t *testing.T) {
	tel := newTelemetryState(true)

	tags, ok := tel.sessionStartTags()
	assert.True(t, ok)
	assert.Equal(t, "docker", tags["executor"])

	_, ok = tel.sessionStartTags()
	assert.False(t, ok)
}

func TestSessionStartNotSentAfterTheSessionEnded(t *testing.T) {
	tel := newTelemetryState(true)
	tel.sessionTags()

	_, ok := tel.sessionStartTags()
	assert.False(t, ok)
}

func TestExitTagsEndAnOpenSessionWithTheResult(t *testing.T) {
	tel := newTelemetryState(false)
	tel.sessionStartTags()

	tags, ok := tel.exitTags("panic")
	assert.True(t, ok)
	assert.Equal(t, "panic", tags["result"])
}

func TestExitTagsSkipSessionsThatEndedOrNeverOpened(t *testing.T) {
	neverOpened := newTelemetryState(false)
	_, ok := neverOpened.exitTags("terminated")
	assert.False(t, ok, "a normal quit before the dashboard also returns nil")

	ended := newTelemetryState(false)
	ended.sessionStartTags()
	ended.setExitChoice("stop_containers")
	ended.sessionTags()
	_, ok = ended.exitTags("panic")
	assert.False(t, ok)
	assert.Equal(t, "stop_containers", ended.exitChoice, "an ended session keeps how it ended")
}

func TestSessionTagsDefaults(t *testing.T) {
	tel := newTelemetryState(false)
	tags, ok := tel.sessionTags()
	assert.True(t, ok)
	assert.Equal(t, "local", tags["executor"])
	assert.Equal(t, "overview", tags["tabs_visited"])
	assert.Equal(t, "quit", tags["result"])
	assert.NotContains(t, tags, "watchers_used")
}

func TestTaskTagsRoundTrip(t *testing.T) {
	tel := newTelemetryState(true)

	_, ok := tel.taskTags("success")
	assert.False(t, ok, "no task began")

	tel.beginTask("cache-clear")
	tags, ok := tel.taskTags("failure")
	assert.True(t, ok)
	assert.Equal(t, "cache-clear", tags["action"])
	assert.Equal(t, "failure", tags["result"])
	assert.Contains(t, tags, "duration_ms")

	_, ok = tel.taskTags("success")
	assert.False(t, ok, "task already reported")
}

func TestDockerStartTagsRequireBegin(t *testing.T) {
	tel := newTelemetryState(true)
	_, ok := tel.dockerStartTags(nil, nil)
	assert.False(t, ok)

	tel.beginDockerStart()
	tags, ok := tel.dockerStartTags(assert.AnError, []string{"Error response from daemon: Bind for 0.0.0.0:3306 failed: port is already allocated"})
	assert.True(t, ok)
	assert.Equal(t, "initial", tags["trigger"])
	assert.Equal(t, "failure", tags["result"])
	assert.Equal(t, "port_in_use", tags["failure_category"])

	tel.beginConfigRestart()
	tags, ok = tel.configRestartTags(nil, nil)
	assert.True(t, ok)
	assert.Equal(t, "config_change", tags["trigger"])
	assert.Equal(t, "success", tags["result"])
	assert.NotContains(t, tags, "failure_category")
}

func TestHealthEventTagsOnePerCheck(t *testing.T) {
	checks := []healthCheck{
		{
			Name:  "PHP version",
			Level: healthCritical,
		},
		{
			Name:  "Memory limit",
			Level: healthOK,
		},
		{
			Name:  "Admin Worker",
			Level: healthWarn,
		},
		{
			Name:  "Flow Builder log level",
			Level: healthWarn,
		},
	}

	events := healthEventTags(checks)
	assert.ElementsMatch(t, []map[string]string{
		{"check": "php_version", "result": "critical"},
		{"check": "memory_limit", "result": "ok"},
		{"check": "admin_worker", "result": "warn"},
		{"check": "flow_builder_log_level", "result": "warn"},
	}, events)
}

func TestInstallOnceLatches(t *testing.T) {
	tel := newTelemetryState(true)
	assert.True(t, tel.installOnce())
	// Quitting the failure screen must not report the install a second time.
	assert.False(t, tel.installOnce())
	assert.False(t, (*telemetryState)(nil).installOnce())
}

func TestBeginInstallAllowsAnotherOutcome(t *testing.T) {
	tel := newTelemetryState(true)
	assert.True(t, tel.installOnce())
	tel.beginInstall()
	assert.True(t, tel.installOnce())
}

func TestHealthOnceLatches(t *testing.T) {
	tel := newTelemetryState(true)
	assert.True(t, tel.healthOnce())
	assert.False(t, tel.healthOnce())
	assert.False(t, (*telemetryState)(nil).healthOnce())
}

func TestNilTelemetryStateIsSafe(t *testing.T) {
	var tel *telemetryState
	tel.markTab(tabConfig)
	tel.countAction()
	tel.setExitChoice("quit")
	tel.beginInstall()
	tel.beginDockerStart()
	tel.beginConfigRestart()
	tel.beginTask("cache-clear")
	tel.watcherStarted(watcherAdmin, false)

	_, ok := tel.sessionTags()
	assert.False(t, ok)
	_, ok = tel.sessionStartTags()
	assert.False(t, ok)
	_, ok = tel.exitTags("terminated")
	assert.False(t, ok)
	_, ok = tel.taskTags("success")
	assert.False(t, ok)
	_, ok = tel.dockerStartTags(nil, nil)
	assert.False(t, ok)
	_, ok = tel.configRestartTags(nil, nil)
	assert.False(t, ok)
}

func TestInstallFailureTags(t *testing.T) {
	tel := &telemetryState{}
	w := installWizard{
		language: "de-DE",
		currency: "EUR",
	}

	f := installFailure{
		failingStep: installStartStep,
		category:    installFailureDatabaseConnection,
	}
	tags := tel.installFailureTags(w, f)

	assert.Equal(t, tracking.ResultFailure, tags[tracking.TagResult])
	assert.Equal(t, installStartStep, tags[tracking.TagFailedStep])
	assert.Equal(t, "db_connection", tags[tracking.TagFailureCategory])
	assert.Equal(t, "de-DE", tags[tracking.TagLanguage])
}

// The failure event must never carry secret-like strings: only the closed-enum
// category is sent, never the raw failure detail or credentials.
func TestInstallFailureTagsNeverLeakSecrets(t *testing.T) {
	tel := &telemetryState{}
	w := installWizard{}
	w.SetPassword("super-secret-pw")

	f := installFailure{
		failingStep: "system:install",
		category:    installFailureDatabaseConnection,
		detail:      `SQLSTATE[HY000] [1045] Access denied for user 'root'@'super-secret-host'`,
	}
	for key, value := range tel.installFailureTags(w, f) {
		assert.NotContains(t, value, "super-secret-pw", "tag %q leaked the password", key)
		assert.NotContains(t, value, "super-secret-host", "tag %q leaked the raw detail", key)
	}
}

func TestInstallFailureTagsFromClassifier(t *testing.T) {
	tel := &telemetryState{}
	failure := classifyInstallFailure([]string{
		"[deployment-helper] SQLSTATE[HY000] [2002] No such file or directory",
	}, nil)
	tags := tel.installFailureTags(installWizard{}, failure)

	assert.Equal(t, "db_connection", tags[tracking.TagFailureCategory])
	assert.Equal(t, installStartStep, tags[tracking.TagFailedStep])
}

func TestWatcherEndTagsCarryPhaseAndProxied(t *testing.T) {
	tel := newTelemetryState(true)

	tel.watcherStarted(watcherStorefront, true)
	tags, ok := tel.watcherEndTags(watcherStorefront, watcherEndSessionEnd)
	assert.True(t, ok)
	assert.Equal(t, "preparing", tags[tracking.TagPhase])
	assert.Equal(t, "true", tags[tracking.TagProxied])

	tel.watcherStarted(watcherAdmin, false)
	tel.watcherProcessStarted(watcherAdmin)
	tags, _ = tel.watcherEndTags(watcherAdmin, watcherEndUserStopped)
	assert.Equal(t, "starting", tags[tracking.TagPhase])
	assert.Equal(t, "false", tags[tracking.TagProxied])

	tel.watcherStarted(watcherAdmin, false)
	tel.watcherProcessStarted(watcherAdmin)
	tel.watcherReady(watcherAdmin)
	tags, _ = tel.watcherEndTags(watcherAdmin, watcherEndCrashed)
	assert.Equal(t, "running", tags[tracking.TagPhase])

	var nilTel *telemetryState
	assert.NotPanics(t, func() {
		tel.watcherReady("unknown")
		nilTel.watcherProcessStarted(watcherAdmin)
	})
}

func TestWatcherFailedStep(t *testing.T) {
	stepErr := &extension.WatcherStepError{
		Step: extension.WatcherStepNPMInstall,
		Err:  errors.New("boom"),
	}
	assert.Equal(t, "npm_install", watcherFailedStep(fmt.Errorf("starting admin watcher: %w", stepErr)))
	assert.Empty(t, watcherFailedStep(errors.New("boom")))
}
