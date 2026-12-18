// Package outboundcompose retains the shared outbound composition contracts still used by the
// Core hook screen and the proposal Decision Brief path: eligibility/ack closure, privacy-filtered
// ContextPack building, airlock guard helpers, purpose/group-review predicates, the doc-brief
// circuit breaker, and anonymous telemetry primitives.
//
// The legacy Core IM style engine (model composer, source-diff dialect detector, group-review
// evaluator, IM telemetry records and the Chinese n-gram table) was removed in Tracking #34534:
// IM rewriting, dialect detection, group review and circuit breaking now live in the official
// outbound-style extension and reach Core through the neutral outbound hook dispatcher. The whole
// package is scheduled for deletion once the proposal-brief vertical code moves in the follow-up
// change.
//
// The package is a pure leaf library (stdlib + visiblewrite + prompts) with zero LLM SDK coupling,
// zero network RPCs, zero exported record fields, and zero hardcoded vendor names.
//
//persona:layer library
package outboundcompose
