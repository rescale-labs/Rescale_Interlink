// Package ratelimit provides rate limiting constants for Rescale API throttle scopes.
package ratelimit

import "time"

// Rescale API Throttle Limits
//
// Rescale's API uses scope-based throttling where endpoints are grouped into scopes,
// and each scope has a shared rate limit. All endpoints in a scope count against the
// same limit, regardless of which specific endpoint is called.
//
// Source: Rescale Platform Documentation
// Retrieved: November 2025

// Base rate limits (from Rescale documentation)
const (
	// UserScopeLimitPerHour is the rate limit for the "user" scope.
	// All /api/v3/* endpoints belong to this scope unless explicitly listed
	// in Rescale's throttle table with a different scope.
	// This is the DEFAULT scope for all v3 API calls.
	UserScopeLimitPerHour = 7200 // 2 requests per second

	// JobSubmissionLimitPerHour is the rate limit for job submission endpoints.
	// Only applies to: POST /api/v2/jobs/{id}/submit/
	JobSubmissionLimitPerHour = 1000 // 0.278 requests per second

	// JobsUsageLimitPerHour is the rate limit for v2 job endpoints (jobs-usage scope).
	// Applies to v2 job query/read operations (not submission).
	// Example: GET /api/v2/jobs/{id}/files/
	JobsUsageLimitPerHour = 90000 // 25 requests per second

	// CredentialAccessLimitPerHour is the rate limit for POST /api/v3/credentials/,
	// which the server counts apart from the user scope.
	CredentialAccessLimitPerHour = 90000 // 25 requests per second
)

// Target rates (requests per second): what our token bucket rate limiters use,
// 85% of each hard limit. The 15% margin keeps us clear of the hard limit, which
// blocks access for an extended time, while leaving room for concurrent
// operations and bursts; the 429 feedback (CheckRetry and the coordinator's
// drain and cooldown) is the safety net if the server rejects requests anyway.
const (
	// UserScopeRatePerSec is 85% of 2 req/sec = 1.7 req/sec
	// Used for all v3 API endpoints (files, folders, jobs, etc.) but credentials
	UserScopeRatePerSec = 1.7

	// JobSubmissionRatePerSec is 85% of 0.278 req/sec = 0.236 req/sec
	// Used only for POST /api/v2/jobs/{id}/submit/
	JobSubmissionRatePerSec = 0.236

	// JobsUsageRatePerSec is 85% of 25 req/sec = 21.25 req/sec
	// Used for v2 job query endpoints (GET /api/v2/jobs/{id}/files/, etc.)
	JobsUsageRatePerSec = 21.25

	// CredentialAccessRatePerSec is 85% of 25 req/sec = 21.25 req/sec
	// Used only for POST /api/v3/credentials/
	CredentialAccessRatePerSec = 21.25
)

// Burst capacities (tokens)
//
// Burst capacity allows rapid initial operations before settling into sustained rate.
// Calculated as: tokens = duration_in_seconds × rate_per_second
const (
	// UserScopeBurstCapacity allows ~88 seconds of burst operations
	// Calculation: 150 tokens ÷ 1.7 req/sec = 88.2 seconds
	// This allows rapid file registration or downloads at startup without throttling
	UserScopeBurstCapacity = 150

	// JobSubmissionBurstCapacity allows ~212 seconds of burst operations
	// Calculation: 50 tokens ÷ 0.236 req/sec = 211.9 seconds
	// Sufficient for batch job submissions
	JobSubmissionBurstCapacity = 50

	// JobsUsageBurstCapacity allows ~14 seconds of burst operations
	// Calculation: 300 tokens ÷ 21.25 req/sec = 14.1 seconds
	// Allows rapid file listing at startup
	JobsUsageBurstCapacity = 300

	// CredentialAccessBurstCapacity is jobs-usage's, which has the same hard limit:
	// 300 tokens ÷ 21.25 req/sec = 14.1 seconds, enough to start a batch of
	// downloads from other users' folders without waiting
	CredentialAccessBurstCapacity = 300
)

// Visibility thresholds for utilization-based rate limit notifications.
//
// Hysteresis prevents flickering between warn and silent states:
//   - Warning activates when utilization >= UtilizationWarnThreshold (60%)
//   - Warning deactivates only when utilization drops below UtilizationSuppressThreshold (50%)
const (
	// UtilizationWarnThreshold is the utilization level above which warnings are emitted.
	UtilizationWarnThreshold = 0.60

	// UtilizationSuppressThreshold is the utilization level below which warnings are suppressed.
	// Must be less than UtilizationWarnThreshold to provide hysteresis.
	UtilizationSuppressThreshold = 0.50

	// NotifyMinInterval is the minimum time between consecutive notifications.
	// Prevents log spam during sustained high-utilization periods.
	NotifyMinInterval = 10 * time.Second
)

// Coordinator self-healing constants
const (
	// RecoveryCheckInterval is how often the background goroutine checks for degraded limiters.
	RecoveryCheckInterval = 30 * time.Second

	// WallClockGapThreshold triggers recovery when the gap between GetLimiter() calls exceeds this.
	// Set well below the coordinator's 5-minute idle timeout.
	WallClockGapThreshold = 2 * time.Minute

	// CoordinatorKeepaliveInterval is how often we ping the coordinator during active transfers.
	// Set well below the coordinator's 5-minute idle timeout.
	CoordinatorKeepaliveInterval = 2 * time.Minute
)
