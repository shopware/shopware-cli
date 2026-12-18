package orchestration

// The wrapped run starts a real container engine, so tests reach its steps
// one by one.
var (
	SelectWrapped           = selectWrapped
	WrappedContainerOptions = wrappedContainerOptions
	WithImageHint           = withImageHint
	WrappedResult           = wrappedResult
)
