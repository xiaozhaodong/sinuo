package tracking

import (
	"testing"

	"sinuo/internal/store"
)

func TestResolveSpeedFallsBackToRequestedFast(t *testing.T) {
	relay := store.BillingChannel{}
	sub := store.BillingChannel{SubscriptionAccount: true}
	cases := []struct {
		name      string
		channel   store.BillingChannel
		request   string
		response  string
		speed     string
		estimated bool
	}{
		{"中转渠道请求 priority 响应未回档位", relay, "priority", "", "fast", true},
		{"中转渠道请求 fast 响应 auto", relay, "fast", "auto", "fast", true},
		{"中转渠道请求 priority 响应 default", relay, "priority", "default", "fast", true},
		{"中转渠道请求标准档响应 default", relay, "", "default", "standard", false},
		{"响应明确 standard 优先于请求 Fast", relay, "priority", "standard", "standard", false},
		{"响应明确 priority", relay, "", "priority", "fast", false},
		{"未知响应档位不猜", relay, "priority", "flex", "", false},
		{"订阅渠道请求 priority 响应 default", sub, "priority", "default", "fast", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := BillingDecision{Channel: c.channel, RequestedSpeed: c.request, ResponseSpeed: c.response}
			d.resolveSpeed("/v1/responses")
			if d.Speed != c.speed || d.Estimated != c.estimated {
				t.Fatalf("speed=%q estimated=%v, want speed=%q estimated=%v", d.Speed, d.Estimated, c.speed, c.estimated)
			}
		})
	}
}
