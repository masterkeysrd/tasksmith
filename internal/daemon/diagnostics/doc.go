// Package diagnostics records debugging artifacts for failures that are hard to
// understand from a short error message.
//
// An [Extractor] recognizes one kind of error and turns it into a [Diagnostic]:
// a short user-facing summary plus an optional artifact holding the full data
// (for example the raw payload that failed to parse). A [Recorder] runs the
// extractors, saves the artifact into a directory with owner-only permissions,
// and returns the summary with the saved path. Supporting a new kind of
// failure means adding an extractor; no recorder or caller changes.
package diagnostics
