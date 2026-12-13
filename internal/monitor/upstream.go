package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"time"

	"gzu-charge-monitor/internal/status"
)

const queryPath = "/index/equipment_api/getInfo"

var labels = map[int]string{0: "空闲", 1: "禁用", 2: "占用", 3: "自己使用中", 4: "故障"}

type sessionSlot struct {
	number int
	client *http.Client
}

func (m *Monitor) newSlot(number int, value string) sessionSlot {
	client := *m.client
	client.Jar, _ = cookiejar.New(nil)
	client.Jar.SetCookies(m.base, []*http.Cookie{{Name: "PHPSESSID", Value: value, Path: "/", HttpOnly: true}})
	return sessionSlot{number, &client}
}

func summarize(raw []byte, id string) (status.Station, error) {
	result := status.Station{ID: id}
	var payload struct {
		Code json.RawMessage `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return result, errors.New("响应格式错误")
	}
	var code string
	if json.Unmarshal(payload.Code, &code) == nil {
		switch code {
		case "INVALID_TOKEN":
			result.Issue = status.IssueToken
			result.State, result.Message = "expired", "登录已失效，请管理员更新启动配置并重启服务"
			return result, nil
		case "EQUIPMENT_OFFLINE":
			result.Issue = status.IssueOffline
			result.FailureReason = status.IssueOffline.Reason()
			result.State, result.Message = "error", "设备离线"
			return result, nil
		}
	}
	if string(payload.Code) != "1" {
		result.Issue = status.IssueDevice
		result.FailureReason = status.IssueDevice.Reason()
		result.State, result.Message = "error", "设备暂不可查询，可能离线或没有权限"
		return result, nil
	}
	var d struct {
		EquipmentNum  string `json:"equipment_num"`
		EquipmentName string `json:"equipment_name"`
		PortCount     int    `json:"port_count"`
		PortStatus    []*int `json:"port_status"`
	}
	if err := json.Unmarshal(payload.Data, &d); err != nil {
		return result, errors.New("响应格式错误")
	}
	if d.EquipmentNum != id || d.PortCount < 1 || d.PortCount > 200 || len(d.PortStatus) != d.PortCount {
		return result, errors.New("设备编号或端口数据不完整")
	}
	free := 0
	for i, state := range d.PortStatus {
		if state == nil {
			return result, errors.New("缺失端口状态")
		}
		label, ok := labels[*state]
		if !ok {
			return result, errors.New("未知端口状态")
		}
		if *state == 0 {
			free++
		}
		result.Ports = append(result.Ports, status.Port{Number: i + 1, Status: *state, Label: label})
	}
	result.Name, result.State = d.EquipmentName, "ok"
	result.Total, result.Free = &d.PortCount, &free
	result.QueriedAt = time.Now().UnixMilli()
	result.LastSuccessAt = result.QueriedAt
	return result, nil
}

// fetch is only called by collect; no HTTP handler calls this method.
func (m *Monitor) fetch(ctx context.Context, admission *roundAdmission, slot sessionSlot, id string) status.Station {
	client := slot.client
	failure := status.Station{ID: id, State: "error", Message: "最近一次采集失败，当前状态未知", Issue: status.IssueNetwork}
	target := *m.base
	target.Path = queryPath
	target.RawQuery = url.Values{"equipment_num": {id}}.Encode()
	target.Fragment = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return failure
	}
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", m.base.String()+"/bike/")
	before := effectiveSession(client.Jar.Cookies(&target))
	resp, err := client.Do(req)
	if err != nil {
		if isRoundTimeout(ctx, err) {
			failure.Issue = status.IssueRoundTimeout
		}
		return failure
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return status.Station{ID: id, State: "expired", Message: "登录失效，请管理员更新配置并重启", Issue: status.Issue401}
	}
	if resp.StatusCode != http.StatusOK {
		failure.Issue = status.IssueHTTP
		switch resp.StatusCode {
		case http.StatusForbidden:
			failure.Issue = status.Issue403
		case http.StatusTooManyRequests:
			failure.Issue = status.Issue429
			admission.throttle(resp.Header.Get("Retry-After"), time.Now())
		}
		return failure
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512001))
	if err != nil || len(raw) > 512000 {
		failure.Issue = status.IssuePayload
		if isRoundTimeout(ctx, err) {
			failure.Issue = status.IssueRoundTimeout
		}
		return failure
	}
	result, err := summarize(raw, id)
	if err != nil {
		failure.Issue = status.IssuePayload
		return failure
	}
	if result.State == "ok" {
		for _, c := range resp.Cookies() {
			if c.Name == "PHPSESSID" && c.Secure && target.Scheme == "http" {
				return status.Station{ID: id, State: "expired", Message: "会话要求安全连接，请管理员检查配置", Issue: status.IssueSecure}
			}
		}
		after := effectiveSession(client.Jar.Cookies(&target))
		if after == "" {
			return status.Station{ID: id, State: "expired", Message: "服务器已删除会话，请更新配置并重启", Issue: status.IssueRemoved}
		}
		if m.stats != nil {
			if err := recordSession(ctx, m.stats, slot.number, before, after, resp.Cookies(), result.QueriedAt); err != nil && ctx.Err() == nil {
				log.Printf("Cookie %d 的轮换观测未能写入", slot.number)
			}
		}
	}
	return result
}

// One worker per configured session. A worker's jar is private, and its
// requests are sequential so upstream session renewal cannot race.
