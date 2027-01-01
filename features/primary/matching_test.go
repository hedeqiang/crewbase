package primary

import "testing"

func TestReconciliationParaphrases(t *testing.T) {
	team := []Worker{{ID: "accountant", Name: "小林", Role: "财务专员，擅长门店对账、核算差额和数据统计", Allowed: true, Score: 0}, {ID: "engineer", Role: "客户端开发", Allowed: true}}
	for _, q := range []string{"统计各店昨天的应收和实收差额", "核对各家门店昨天应收和实收差了多少", "查查昨天哪几家店少收了钱，各差多少"} {
		got := choose(q, team, nil)
		if got != "accountant" {
			t.Errorf("%q routed to %q", q, got)
		}
	}
}
