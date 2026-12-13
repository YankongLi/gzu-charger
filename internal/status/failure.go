package status

// Only fixed, allowlisted reasons cross the admin boundary. Raw upstream bodies,
// request URLs, errors and session values are never included.
type Issue string

const (
	IssueNetwork Issue = "连接平台失败或超时"
	Issue401     Issue = "平台拒绝登录（HTTP 401）"
	IssueToken   Issue = "平台拒绝会话（INVALID_TOKEN）"
	IssueSecure  Issue = "平台要求安全会话，但当前连接使用 HTTP"
	IssueRemoved Issue = "平台已清除会话"
	Issue403     Issue = "平台拒绝本次查询（HTTP 403）；会话未停用"
	Issue429     Issue = "平台请求过于频繁（HTTP 429）"
	IssueHTTP    Issue = "平台返回异常 HTTP 状态"
	IssuePayload Issue = "平台返回的设备数据不完整或格式异常"
	IssueDevice  Issue = "平台未返回可用设备数据，可能离线或没有权限"
	IssueOffline Issue = "设备离线"
)

// failureReason is a machine-readable counterpart to the fixed operator-facing
// collectionIssue. Neither upstream codes nor messages are copied verbatim.
type FailureReason string

const (
	UnknownFailure    FailureReason = "unknown"
	RateLimitCooldown FailureReason = "rate_limit_cooldown"
	BudgetExhausted   FailureReason = "budget_exhausted"
	IssueRoundTimeout Issue         = "设备查询达到本轮采集时限"
)

var failureReasons = map[Issue]FailureReason{
	IssueOffline:      "equipment_offline",
	IssueDevice:       "device_unavailable",
	IssueNetwork:      "network_error",
	Issue403:          "http_forbidden",
	Issue429:          "rate_limited",
	IssueRoundTimeout: "round_timeout",
	IssueHTTP:         "http_error",
	IssuePayload:      "invalid_payload",
	Issue401:          "http_unauthorized",
	IssueToken:        "invalid_token",
	IssueSecure:       "secure_session_required",
	IssueRemoved:      "session_removed",
}

func (r FailureReason) Allowed() bool {
	if r == UnknownFailure || r == RateLimitCooldown || r == BudgetExhausted {
		return true
	}
	for _, reason := range failureReasons {
		if r == reason {
			return true
		}
	}
	return false
}

func (i Issue) Reason() FailureReason { return failureReasons[i] }
