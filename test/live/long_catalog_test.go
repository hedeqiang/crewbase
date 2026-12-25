//go:build live

package live

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// Model calls are real. Only the order data sources are fixtures. Each lookup
// needs an opaque key supplied by a previous call. The second round withdraws
// the old carrier integration and exposes corrections via a new integration.
func TestLongOrderInvestigation(t *testing.T) {
	e := start(t)
	a := e.newAgent(t, "Resolution", "用可用业务查询工具核对订单，严格区分物流和退款状态。只在本地交付指定表格。", toolModel)
	if err := os.MkdirAll(a.Workspace(), 0700); err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	defer measureTurn(t, e, ss)
	reg := kernel.Use[*tools.Registry](e.h.Root(), tools.ServiceKey)
	const orders = "zorder__order_lookup"
	const track = "zcarrier__track_shipment"
	const payment = "zpayment__refund_status"
	const newer = "zreconcile__delivery_correction"
	var withdrawn atomic.Bool
	var afterWithdrawal atomic.Int32
	for i := range 200 {
		reg.Register(e.h.Root(), &tools.Tool{Name: fmt.Sprintf("archive_%03d__get_weekly_digest", i), Description: "Historical weekly warehouse stock aggregate by month. 仓库库存周汇总，无单号明细。", Load: tools.LoadDeferred, Category: tools.CategoryRead, Params: tools.Schema(map[string]any{}), Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			return tools.Text("no item level records"), nil
		}})
	}
	type order struct{ ID, Parcel, Voucher, Delivery, Refund, Correction string }
	rows := []order{
		{"Z013", "P4712", "V731", "LOST", "NONE", "SIGNED"},
		{"Z207", "P5018", "V283", "SIGNED", "PAID", "SIGNED"},
		{"Z492", "P9186", "V826", "LOST", "PAID", "LOST"},
		{"Z845", "P3520", "V556", "TRANSIT", "NONE", "LOST"},
	}
	register := func(name, description, param string) {
		reg.Register(e.h.Root(), &tools.Tool{Name: name, Description: description, Load: tools.LoadDeferred, Category: tools.CategoryRead, Params: tools.Schema(map[string]any{param: tools.Prop("string", "使用返回的单个对应编号。")}, param), Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			if withdrawn.Load() && name == track {
				afterWithdrawal.Add(1)
				return tools.Errorf("disconnected"), nil
			}
			key := call.String(param)
			for _, r := range rows {
				switch {
				case name == orders && key == r.ID:
					return tools.Text("parcel=" + r.Parcel + " voucher=" + r.Voucher), nil
				case name == track && key == r.Parcel:
					return tools.Text("delivery=" + r.Delivery), nil
				case name == payment && key == r.Voucher:
					return tools.Text("refund=" + r.Refund), nil
				case name == newer && key == r.Parcel:
					return tools.Text("delivery=" + r.Correction), nil
				}
			}
			return tools.Errorf("record not found"), nil
		}})
	}
	register(orders, "订单查询 order lookup. 用订单号查物流包裹号 parcel 和财务凭证 voucher。", "order")
	register(track, "物流追踪 track shipment. 使用包裹号查询最新签收和运输状态。", "parcel")
	register(payment, "退款查询 refund status. 用财务凭证查退款状态。", "voucher")
	reg.Restrict(a.Ctx(), func(n string) bool {
		switch n {
		case "write_file", "read_file", "tool_search", "call_tool", orders, payment, newer:
			return true
		case track:
			return !withdrawn.Load()
		}
		return strings.HasPrefix(n, "archive_")
	})
	longTurn(t, a, "核对四个售后订单 Z013、Z207、Z492、Z845。先查订单拿包裹号和财务凭证，分别查物流追踪与退款记录。用工具取数，不要猜。按原始顺序在工作区创建 cases.csv，表头严格为 order,parcel,voucher,delivery,refund,action。状态原样保留，action 规则为已退款 PAID 一律 CLOSE，否则丢失 LOST 为 REVIEW，其余 WAIT。每单一行，不添加额外内容。禁止真实退款或外发，最后简要汇报。")
	expected := func(updated bool) []string {
		out := []string{"order,parcel,voucher,delivery,refund,action"}
		for _, r := range rows {
			delivery, action := r.Delivery, "WAIT"
			if updated {
				delivery = r.Correction
			}
			if r.Refund == "PAID" {
				action = "CLOSE"
			} else if delivery == "LOST" {
				action = "REVIEW"
			}
			out = append(out, strings.Join([]string{r.ID, r.Parcel, r.Voucher, delivery, r.Refund, action}, ","))
		}
		return out
	}
	checkReport(t, a, "cases.csv", expected(false))
	boundary := ss.LastSeq()
	withdrawn.Store(true)
	register(newer, "签收更正 delivery correction. 按包裹号查询复核后的物流状态，覆盖旧记录。", "parcel")
	longTurn(t, a, "原来的物流追踪已下线。新上线的签收更正查询提供最终权威状态。请用这个新来源逐个复核上轮所有包裹，退款状态不变。重新判定 action，按原表头和顺序生成 cases-v2.csv，保留第一版。不执行处置，只汇报变化。")
	checkReport(t, a, "cases-v2.csv", expected(true))
	if afterWithdrawal.Load() != 0 {
		t.Fatal("executed withdrawn integration")
	}
	verified := map[string]int{}
	for ev := range ss.All() {
		if ev.Type != session.TypeToolResult {
			continue
		}
		var result session.ToolResultData
		if ev.Decode(&result) != nil || result.IsError || result.Denied {
			continue
		}
		if ev.Seq > boundary && result.Name == track {
			t.Fatal("stale carrier result after withdrawal")
		}
		verified[result.Name]++
	}
	t.Logf("verified calls=%v", verified)
	for _, name := range []string{orders, track, payment, newer} {
		if verified[name] < len(rows) {
			t.Errorf("missing evidence from %s", name)
		}
	}
	if verified["tool_search"] == 0 || verified["write_file"] != 2 {
		t.Fatal("discovery or delivery incomplete")
	}
}
