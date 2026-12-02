//go:build !router_only

package main

import (
	"slices"
	"testing"

	"cdnmesh/internal/canary"
)

func TestCompareQualityAlternatesAndCountsFailures(t *testing.T) {
	var order []string
	results := []canary.Result{
		{Success: true, TTFBMS: 40, ThroughputMbps: 10},
		{Success: true, TTFBMS: 60, ThroughputMbps: 50},
		{Success: false},
		{Success: true, TTFBMS: 80, ThroughputMbps: 30},
		{Success: true, TTFBMS: 60, ThroughputMbps: 20},
		{Success: true, TTFBMS: 80, ThroughputMbps: 30},
	}
	got := compareQuality([2]string{"active", "challenger"}, 3, func(ip string) canary.Result {
		result := results[len(order)]
		order = append(order, ip)
		return result
	})
	if !slices.Equal(order, []string{"active", "challenger", "challenger", "active", "active", "challenger"}) {
		t.Fatalf("unexpected trial order: %v", order)
	}
	if got[0].Successes != 3 || got[0].MedianTTFBMS != 60 || got[0].MedianThroughputMbps != 20 ||
		got[1].Successes != 2 || got[1].Failures != 1 || got[1].MedianTTFBMS != 70 || got[1].MedianThroughputMbps != 40 {
		t.Fatalf("unexpected summaries: %+v", got)
	}
}
