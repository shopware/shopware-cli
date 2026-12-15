package orchestration

// WrappedResult exposes the exit code mapping of a wrapped CLI to tests.
var WrappedResult = wrappedResult

// RunInContainerOn exposes RunInContainer with the runtime constructor to
// tests, which pass a fake runtime.
var RunInContainerOn = runInContainer
