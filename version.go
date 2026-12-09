package frugal

// Version is the SDK version reported as the OpenTelemetry instrumentation
// scope version on every emitted metric.
const Version = "0.9.0"

// instrumentationName is the OpenTelemetry instrumentation scope name, shared
// with the Node and Python SDKs so all three report under one scope.
const instrumentationName = "frugal-metrics"
