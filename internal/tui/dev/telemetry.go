package dev

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopware/shopware-cli/internal/extension"
	"github.com/shopware/shopware-cli/internal/shop/install"
	"github.com/shopware/shopware-cli/internal/tracking"
)

// Event names and tag keys live in the tracking package (tracking.EventDev*,
// tracking.Tag*) so every Track caller shares one vocabulary; the constants
// below are values specific to the dev TUI's events.

// Values of the watcher event's "result" tag: how a watcher run ended.
const (
	watcherEndPrepFailed  = "prep_failed"
	watcherEndCrashed     = "crashed"
	watcherEndUserStopped = "user_stopped"
	watcherEndSessionEnd  = "session_end"
)

// Values of the watcher event's "phase" tag: how far a run got when it ended.
const (
	watcherPhasePreparing = "preparing"
	watcherPhaseStarting  = "starting"
	watcherPhaseRunning   = "running"
)

// Values of the session event's "result" tag: how the session ended.
const (
	exitStopContainers = "stop_containers"
	exitKeepRunning    = "keep_running"
	exitQuit           = "quit"
	// An open dashboard that ended without its quit paths.
	exitTerminated  = "terminated"
	exitInterrupted = "interrupted"
	exitPanic       = "panic"
	exitError       = "error"
)

// telemetryState accumulates anonymous usage data for one TUI session. It is
// held by pointer on Model so Bubble Tea's value copies all share it. Tests
// construct Model directly without it, so every method is nil-safe.
type telemetryState struct {
	sessionStart time.Time
	executor     string

	tabsVisited      map[string]struct{}
	watchersUsed     map[string]struct{}
	actionCount      int
	exitChoice       string
	sessionSent      bool
	sessionStartSent bool

	installStart    time.Time
	installReported bool
	dockerStart     time.Time
	restartStart    time.Time
	watcherRuns     map[string]*watcherRun
	taskAction      string
	taskStart       time.Time
	healthSent      bool
}

func newTelemetryState(dockerMode bool) *telemetryState {
	executorType := "local"
	if dockerMode {
		executorType = "docker"
	}
	return &telemetryState{
		sessionStart: time.Now(),
		executor:     executorType,
		tabsVisited:  map[string]struct{}{"overview": {}},
		watchersUsed: map[string]struct{}{},
		watcherRuns:  map[string]*watcherRun{},
	}
}

// watcherRun is what the watcher event needs about one run while it lasts.
type watcherRun struct {
	started time.Time
	proxied bool
	phase   string
}

// trackEvent sends one anonymous usage event without blocking the UI: the
// send (including DNS resolution) runs in a goroutine with a short timeout.
var trackEvent = func(name string, tags map[string]string) {
	go trackEventNow(name, tags)
}

// trackEventNow sends synchronously. Quit paths must use it — a goroutine
// started right before tea.Quit would race the process exit. It deliberately
// uses context.Background(): quit-path events must still send when the
// command context was already cancelled by a signal.
var trackEventNow = func(name string, tags map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	tracking.Track(ctx, name, tags)
}

func (t *telemetryState) markTab(tab activeTab) {
	if t == nil || int(tab) >= len(tabNames) {
		return
	}
	t.tabsVisited[strings.ToLower(tabNames[tab])] = struct{}{}
}

func (t *telemetryState) countAction() {
	if t == nil {
		return
	}
	t.actionCount++
}

func (t *telemetryState) setExitChoice(choice string) {
	if t == nil {
		return
	}
	t.exitChoice = choice
}

// sessionStartTags builds the project.dev.session_start event and marks it
// sent, so the event fires at most once per session and never after the
// session ended, for example when a slow install check lands after quitting.
func (t *telemetryState) sessionStartTags() (map[string]string, bool) {
	if t == nil || t.sessionStartSent || t.sessionSent {
		return nil, false
	}
	t.sessionStartSent = true
	return map[string]string{
		tracking.TagExecutor: t.executor,
	}, true
}

// sessionTags builds the project.dev.session event and marks it sent, so the
// event fires at most once even when several quit paths run.
func (t *telemetryState) sessionTags() (map[string]string, bool) {
	if t == nil || t.sessionSent {
		return nil, false
	}
	t.sessionSent = true

	exit := t.exitChoice
	if exit == "" {
		exit = exitQuit
	}
	tags := map[string]string{
		tracking.TagExecutor:    t.executor,
		tracking.TagDurationMS:  durationMS(time.Since(t.sessionStart)),
		tracking.TagTabsVisited: joinSet(t.tabsVisited),
		tracking.TagActions:     strconv.Itoa(t.actionCount),
		tracking.TagResult:      exit,
	}
	if len(t.watchersUsed) > 0 {
		tags[tracking.TagWatchersUsed] = joinSet(t.watchersUsed)
	}
	return tags, true
}

// exitTags builds the session event for an open dashboard that ended without
// its quit paths. A normal quit before the dashboard opens also ends the
// program cleanly, so only a started session that has not ended yet is
// reported.
func (t *telemetryState) exitTags(result string) (map[string]string, bool) {
	if t == nil || !t.sessionStartSent || t.sessionSent {
		return nil, false
	}
	t.exitChoice = result
	return t.sessionTags()
}

func (t *telemetryState) beginInstall() {
	if t == nil {
		return
	}
	t.installStart = time.Now()
	t.installReported = false
}

// installOnce reports whether an install outcome should still be sent and
// latches, so quitting the failure screen doesn't add a second event on top
// of the already-reported failure.
func (t *telemetryState) installOnce() bool {
	if t == nil || t.installReported {
		return false
	}
	t.installReported = true
	return true
}

// installTags builds the project.dev.install event. The wizard's choices are
// only included once made (an event for a run cancelled on the language step
// carries no language tag). Credentials are never sent — only whether the
// defaults were changed.
func (t *telemetryState) installTags(result string, w installWizard) map[string]string {
	tags := map[string]string{tracking.TagResult: result}
	if t != nil && !t.installStart.IsZero() {
		tags[tracking.TagDurationMS] = durationMS(time.Since(t.installStart))
	}
	if w.language != "" {
		tags[tracking.TagLanguage] = w.language
	}
	if w.currency != "" {
		tags[tracking.TagCurrency] = w.currency
	}
	if w.step == installStepCredentials || result == tracking.ResultSuccess || result == tracking.ResultFailure {
		custom := w.Username() != install.DefaultAdminUsername || w.Password() != install.DefaultAdminPassword
		tags[tracking.TagCustomCredentials] = strconv.FormatBool(custom)
	}
	tags[tracking.TagInteractive] = "true"
	return tags
}

// installFailureTags builds the project.dev.install event for a failed run. It
// enriches the base install tags with the classified failure record so the
// dashboard can tell *why* an install dropped off, not just the coarse step.
// Only the closed-enum category is sent — the raw failure detail is never a tag.
func (t *telemetryState) installFailureTags(w installWizard, f installFailure) map[string]string {
	tags := t.installTags(tracking.ResultFailure, w)
	tags[tracking.TagFailedStep] = f.failingStep
	tags[tracking.TagFailureCategory] = string(f.category)
	return tags
}

func installStepTagName(step installStep) string {
	switch step {
	case installStepAsk:
		return "ask"
	case installStepLanguage:
		return "language"
	case installStepCurrency:
		return "currency"
	case installStepCredentials:
		return "credentials"
	}
	return "unknown"
}

// migrationWizardTags builds the project.dev.migration_wizard event.
// duration_ms is only present once the user has left the welcome screen
// (startedAt is set on the welcome confirm).
func migrationWizardTags(result string, sg migrationWizard) map[string]string {
	tags := map[string]string{tracking.TagResult: result}
	if !sg.startedAt.IsZero() {
		tags[tracking.TagDurationMS] = durationMS(time.Since(sg.startedAt))
	}
	switch result {
	case tracking.ResultCancelled:
		tags[tracking.TagAbandonedAt] = migrationStepTagName(sg.step)
	case tracking.ResultCompleted, tracking.ResultFailed:
		if sg.phpCursor >= 0 && sg.phpCursor < len(sg.phpVersions) {
			tags[tracking.TagPHPVersion] = sg.phpVersions[sg.phpCursor]
		}
	}
	if result == tracking.ResultCompleted {
		tags[tracking.TagDeploymentHelperAdded] = strconv.FormatBool(sg.deploymentHelperAdded)
	}
	return tags
}

func migrationStepTagName(step migrationStep) string {
	switch step {
	case migrationStepWelcome:
		return "welcome"
	case migrationStepAdminUser:
		return "admin_user"
	case migrationStepDockerPHP:
		return "docker_php"
	case migrationStepReview:
		return "review"
	case migrationStepDone:
		return "done"
	}
	return "unknown"
}

func (t *telemetryState) beginDockerStart() {
	if t == nil {
		return
	}
	t.dockerStart = time.Now()
}

func (t *telemetryState) dockerStartTags(err error, output []string) (map[string]string, bool) {
	if t == nil || t.dockerStart.IsZero() {
		return nil, false
	}
	started := t.dockerStart
	t.dockerStart = time.Time{}
	return dockerStartEventTags("initial", started, err, output), true
}

func (t *telemetryState) beginConfigRestart() {
	if t == nil {
		return
	}
	t.restartStart = time.Now()
}

func (t *telemetryState) configRestartTags(err error, output []string) (map[string]string, bool) {
	if t == nil || t.restartStart.IsZero() {
		return nil, false
	}
	started := t.restartStart
	t.restartStart = time.Time{}
	return dockerStartEventTags("config_change", started, err, output), true
}

func dockerStartEventTags(trigger string, started time.Time, err error, output []string) map[string]string {
	tags := map[string]string{
		tracking.TagTrigger:    trigger,
		tracking.TagResult:     resultTag(err),
		tracking.TagDurationMS: durationMS(time.Since(started)),
	}
	if err != nil {
		tags[tracking.TagFailureCategory] = string(classifyDockerStartFailure(output))
	}
	return tags
}

func (t *telemetryState) beginTask(action string) {
	if t == nil {
		return
	}
	t.actionCount++
	t.taskAction = action
	t.taskStart = time.Now()
}

func (t *telemetryState) taskTags(result string) (map[string]string, bool) {
	if t == nil || t.taskAction == "" {
		return nil, false
	}
	tags := map[string]string{
		tracking.TagAction:     t.taskAction,
		tracking.TagResult:     result,
		tracking.TagDurationMS: durationMS(time.Since(t.taskStart)),
	}
	t.taskAction = ""
	return tags, true
}

func (t *telemetryState) watcherStarted(name string, proxied bool) {
	if t == nil {
		return
	}
	if _, ok := t.watcherRuns[name]; ok {
		return
	}
	t.watcherRuns[name] = &watcherRun{
		started: time.Now(),
		proxied: proxied,
		phase:   watcherPhasePreparing,
	}
	t.watchersUsed[watcherTagName(name)] = struct{}{}
}

// watcherProcessStarted records that preparation succeeded and the dev server is starting.
func (t *telemetryState) watcherProcessStarted(name string) {
	t.setWatcherPhase(name, watcherPhaseStarting)
}

// watcherReady records that the dev server answers.
func (t *telemetryState) watcherReady(name string) {
	t.setWatcherPhase(name, watcherPhaseRunning)
}

func (t *telemetryState) setWatcherPhase(name, phase string) {
	if t == nil {
		return
	}
	if run, ok := t.watcherRuns[name]; ok {
		run.phase = phase
	}
}

// watcherEndTags builds the project.dev.watcher event for one watcher run and
// forgets the run, so follow-up messages for the same run (a logDoneMsg after
// a user stop, a watcherRunningMsg error after a stop during preparation)
// don't produce a second event.
func (t *telemetryState) watcherEndTags(name, result string) (map[string]string, bool) {
	if t == nil {
		return nil, false
	}
	run, ok := t.watcherRuns[name]
	if !ok {
		return nil, false
	}
	delete(t.watcherRuns, name)
	return map[string]string{
		tracking.TagWatcher:    watcherTagName(name),
		tracking.TagResult:     result,
		tracking.TagPhase:      run.phase,
		tracking.TagProxied:    strconv.FormatBool(run.proxied),
		tracking.TagDurationMS: durationMS(time.Since(run.started)),
	}, true
}

// watcherFailedStep returns the preparation step recorded on err, if any.
func watcherFailedStep(err error) string {
	var stepErr *extension.WatcherStepError
	if errors.As(err, &stepErr) {
		return stepErr.Step
	}
	return ""
}

func watcherTagName(name string) string {
	if name == watcherStorefront {
		return "storefront"
	}
	return "admin"
}

// healthOnce reports whether the health event should be sent and latches, so
// re-running the checks (e.g. after a config-change restart) doesn't send a
// second snapshot per session.
func (t *telemetryState) healthOnce() bool {
	if t == nil || t.healthSent {
		return false
	}
	t.healthSent = true
	return true
}

// healthEventTags turns the setup-health report into one event per check,
// tagged with the check name ("PHP version" → php_version) and its level as
// the result. Reusing the shared check/result keys keeps the events
// aggregatable in ClickHouse without per-check schema knowledge.
func healthEventTags(checks []healthCheck) []map[string]string {
	events := make([]map[string]string, 0, len(checks))
	for _, c := range checks {
		events = append(events, map[string]string{
			tracking.TagCheck:  strings.ReplaceAll(strings.ToLower(c.Name), " ", "_"),
			tracking.TagResult: c.Level.tagValue(),
		})
	}
	return events
}

func (l healthLevel) tagValue() string {
	switch l {
	case healthOK:
		return "ok"
	case healthWarn:
		return "warn"
	case healthCritical:
		return "critical"
	default:
		return "ok"
	}
}

func resultTag(err error) string {
	if err != nil {
		return tracking.ResultFailure
	}
	return tracking.ResultSuccess
}

func durationMS(d time.Duration) string {
	return strconv.FormatInt(d.Milliseconds(), 10)
}

func joinSet(set map[string]struct{}) string {
	values := make([]string, 0, len(set))
	for v := range set {
		values = append(values, v)
	}
	slices.Sort(values)
	return strings.Join(values, ",")
}
