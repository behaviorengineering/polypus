package observability

// UsageRecorder receives token totals after a successful LLM response overlay.
// The gateway injects this on BifrostOTelTracer; nil is safe.
type UsageRecorder func(prompt, completion, total int64)
