package main

import "time"

// Only fixed, allowlisted reasons cross the admin boundary. Raw upstream bodies,
// request URLs, errors and session values are never included.
type collectionIssue string

const (
	issueNetwork collectionIssue = "连接平台失败或超时"
	issue401     collectionIssue = "平台拒绝登录（HTTP 401）"
	issueToken   collectionIssue = "平台拒绝会话（INVALID_TOKEN）"
	issueSecure  collectionIssue = "平台要求安全会话，但当前连接使用 HTTP"
	issueRemoved collectionIssue = "平台已清除会话"
	issue403     collectionIssue = "平台拒绝本次查询（HTTP 403）；会话未停用"
	issue429     collectionIssue = "平台请求过于频繁（HTTP 429）"
	issueHTTP    collectionIssue = "平台返回异常 HTTP 状态"
	issuePayload collectionIssue = "平台返回的设备数据不完整或格式异常"
	issueDevice  collectionIssue = "平台未返回可用设备数据，可能离线或没有权限"
	issueOffline collectionIssue = "设备离线"
)

type slotObservation struct {
	accepted, failed int
	issue            collectionIssue
	expired          bool
}

func (o *slotObservation) record(s Station) {
	switch s.State {
	case "ok":
		o.accepted++
	case "expired":
		o.expired, o.issue = true, s.issue
	default:
		o.failed++
		if o.issue == "" {
			o.issue = s.issue
		}
	}
}

type collectionProgress struct {
	configured [3]bool
	slots      [3]slotObservation
	last       int64 // completed batch under this configuration; not a restored cache timestamp
}

type slotView struct {
	Number               int
	State, Title, Detail string
}

type collectionView struct {
	Demo                  bool
	State, Title, Detail  string
	Last, Next            string
	Known, Unknown, Total int
	Slots                 []slotView
}

func collectionTime(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).In(beijing).Format("01-02 15:04:05")
}

func (m *Monitor) collectionView(demo bool) collectionView {
	if m == nil {
		return collectionView{State: "unconfigured", Title: "没有采集状态", Detail: "此实例没有连接采集器。"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.collectionViewLocked(demo, time.Now())
}

func (m *Monitor) collectionViewLocked(demo bool, now time.Time) collectionView {
	coverage := m.coverageLocked(now)
	v := collectionView{Demo: demo, Total: coverage.total, Known: coverage.fresh, Unknown: coverage.total - coverage.fresh}
	v.Last, v.Next = collectionTime(m.collection.last), collectionTime(m.nextRefreshAt)
	if demo {
		v.State, v.Title, v.Detail = "demo", "正在查看演示数据", "这里只生成模拟数据，不会请求充电平台，也不能验证真实 Cookie。"
		v.Last = collectionTime(m.lastCollectedAt)
		return v
	}
	switch {
	case m.auth == "unconfigured":
		v.State, v.Title, v.Detail = "unconfigured", "尚未配置平台会话", "在下方填写新的 Cookie，保存后会开始首轮采集。"
	case m.auth == "expired":
		v.State, v.Title, v.Detail = "expired", "会话已失效，采集暂停", "查看下方槽位的原因，替换失效会话。保存相同的值不会重新启用失效槽位。"
	case m.collection.last == 0 && m.collecting:
		v.State, v.Title, v.Detail = "running", "正在用当前配置采集", "这一轮结束后才会显示平台结果，不需要刷新或重启。"
	case m.collection.last == 0:
		v.State, v.Title, v.Detail = "pending", "等待当前配置的首轮采集", "配置已经加载，尚未收到平台结果。"
	case v.Known == 0 && coverage.stale > 0:
		v.State, v.Title, v.Detail = "stale", "最近采集结果已过期", "旧数据不计为有效设备，等待下一轮完成。"
	case v.Known == 0:
		v.State, v.Title, v.Detail = "failed", "这一轮没有有效设备数据", "查看槽位原因；连接或设备出错不一定意味着会话失效。"
	case v.Unknown > 0:
		v.State, v.Title, v.Detail = "partial", "已取得部分设备数据", "已收到有效数据，剩余设备状态未知。请查看各槽位结果。"
	default:
		v.State, v.Title, v.Detail = "healthy", "采集正常", "平台已返回全部设备的有效数据。各槽位是否已验证见下方。"
	}
	for i, o := range m.collection.slots {
		s := slotView{Number: i + 1}
		switch {
		case !m.collection.configured[i]:
			s.State, s.Title, s.Detail = "empty", "未配置", "此槽位没有参与采集。"
		case o.expired:
			s.State, s.Title, s.Detail = "expired", "会话失效", string(o.issue)
		case o.accepted > 0 && o.failed > 0:
			s.State, s.Title, s.Detail = "partial", "会话可用，部分查询失败", string(o.issue)
		case o.accepted > 0:
			s.State, s.Title, s.Detail = "healthy", "会话验证通过", "平台已返回有效设备数据。"
		case o.failed > 0:
			s.State, s.Title, s.Detail = "failed", "查询失败", string(o.issue)
		default:
			s.State, s.Title, s.Detail = "waiting", "尚未验证", "等待该槽位被分配设备并完成查询。"
		}
		v.Slots = append(v.Slots, s)
	}
	return v
}
