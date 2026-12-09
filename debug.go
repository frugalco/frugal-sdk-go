// Debug / log callback.
//
// Lets a customer observe the SDK's own structural diagnostics — missing or
// invalid configuration, instrument-build failures, cardinality-cap hits,
// persistent export failures — through a single registered callback. This is
// NOT a per-call trace: only structural or persistent problems are emitted,
// never the ordinary transient per-call API errors that belong to the caller.
//
// Safe by construction: a panicking customer callback can never escape (every
// invocation is recovered), and emissions made before a callback is registered
// are held in a small bounded buffer and replayed on registration.

package frugal

import "sync"

// LogLevel is the severity of a diagnostic passed to a DebugCallback.
type LogLevel string

// The severities a DebugCallback can receive.
const (
	// LevelInfo reports a benign structural fact.
	LevelInfo LogLevel = "info"
	// LevelWarn reports a misconfiguration the SDK worked around.
	LevelWarn LogLevel = "warn"
	// LevelError reports a persistent failure such as a failing exporter.
	LevelError LogLevel = "error"
)

// DebugCallback receives the SDK's structural diagnostics. The context map may
// be nil. Implementations should be fast and must not assume they are called
// from any particular goroutine; a panicking callback is recovered and ignored.
type DebugCallback func(level LogLevel, message string, context map[string]any)

// maxDebugBuffer caps the replay buffer so an app that never registers a
// callback cannot grow memory without bound. Oldest entries are dropped first.
const maxDebugBuffer = 50

type debugEntry struct {
	level   LogLevel
	message string
	context map[string]any
}

var (
	debugMu       sync.Mutex
	debugCallback DebugCallback
	debugBuffer   []debugEntry
	debugOnceKeys = make(map[string]struct{})
)

// invokeDebug calls the customer callback with a recover guard. A panicking
// callback must never escape into SDK or customer code.
func invokeDebug(cb DebugCallback, level LogLevel, message string, context map[string]any) {
	defer func() {
		_ = recover()
	}()
	cb(level, message, context)
}

// SetDebugCallback registers the debug callback, or clears it when cb is nil.
//
// On registration of a non-nil callback the bounded replay buffer of
// diagnostics emitted before registration is replayed through the callback in
// order, then cleared. Replay happens outside the SDK's internal lock, so a
// callback that itself emits (or blocks) cannot deadlock or serialize the SDK.
func SetDebugCallback(cb DebugCallback) {
	debugMu.Lock()
	debugCallback = cb
	if cb == nil {
		debugMu.Unlock()
		return
	}
	pending := debugBuffer
	debugBuffer = nil
	debugMu.Unlock()

	for _, entry := range pending {
		invokeDebug(cb, entry.level, entry.message, entry.context)
	}
}

// emitLog emits a structural diagnostic. When no callback is registered yet the
// entry is held in the bounded replay buffer. The callback is always invoked
// outside the lock.
func emitLog(level LogLevel, message string, context map[string]any) {
	debugMu.Lock()
	cb := debugCallback
	if cb == nil {
		debugBuffer = append(debugBuffer, debugEntry{level: level, message: message, context: context})
		if overflow := len(debugBuffer) - maxDebugBuffer; overflow > 0 {
			// Drop the oldest entries, compacting in place so the dropped
			// contexts are not retained by the backing array.
			copy(debugBuffer, debugBuffer[overflow:])
			clear(debugBuffer[maxDebugBuffer:])
			debugBuffer = debugBuffer[:maxDebugBuffer]
		}
		debugMu.Unlock()
		return
	}
	debugMu.Unlock()

	invokeDebug(cb, level, message, context)
}

// emitLogOnce emits a diagnostic at most once per key. The de-dupe set persists
// for the process lifetime — use it for steady-state conditions that would
// otherwise spam (cardinality-cap hits, repeated setup failures). The
// consecutive-export-failure signal re-arms through its own counter in the
// export-health wrapper and must NOT use this.
func emitLogOnce(key string, level LogLevel, message string, context map[string]any) {
	debugMu.Lock()
	if _, seen := debugOnceKeys[key]; seen {
		debugMu.Unlock()
		return
	}
	debugOnceKeys[key] = struct{}{}
	debugMu.Unlock()

	emitLog(level, message, context)
}

// resetDebugForTests clears the callback, replay buffer, and once-keys.
func resetDebugForTests() {
	debugMu.Lock()
	defer debugMu.Unlock()
	debugCallback = nil
	debugBuffer = nil
	clear(debugOnceKeys)
}

// debugBufferLenForTests reports how many diagnostics are currently buffered.
func debugBufferLenForTests() int {
	debugMu.Lock()
	defer debugMu.Unlock()
	return len(debugBuffer)
}
