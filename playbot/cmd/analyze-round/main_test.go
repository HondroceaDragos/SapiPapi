package main

import (
	"strings"
	"testing"
)

func TestAnalyzeLogExtractsPriorsAndFingerprints(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"tsMs":1000,"tick":{"tick":0,"phase":"AUCTION","leaderboard":[{"teamName":"Alpha","balance":100000},{"teamName":"Whale","balance":100000},{"teamName":"Passive","balance":100000}]}}`,
		`{"tsMs":14500,"auction":{"roundId":1,"storeName":"S1","currentHighBid":60000,"currentLeader":"Whale","endsAtEpochMs":15000,"status":"OPEN"}}`,
		`{"tsMs":15010,"auction":{"roundId":1,"storeName":"S1","currentHighBid":60000,"currentLeader":"Whale","endsAtEpochMs":15000,"status":"CLOSED","winOutcome":"HIGH_BIDDER"}}`,
		`{"tsMs":24400,"auction":{"roundId":2,"storeName":"S2","currentHighBid":55000,"currentLeader":"Whale","endsAtEpochMs":25000,"status":"OPEN"}}`,
		`{"tsMs":25010,"auction":{"roundId":2,"storeName":"S2","currentHighBid":55000,"currentLeader":"Whale","endsAtEpochMs":25000,"status":"CLOSED","winOutcome":"HIGH_BIDDER"}}`,
		`{"tsMs":34600,"auction":{"roundId":3,"storeName":"S3","currentHighBid":20000,"currentLeader":"Alpha","endsAtEpochMs":35000,"status":"OPEN"}}`,
		`{"tsMs":35010,"auction":{"roundId":3,"storeName":"S3","currentHighBid":20000,"currentLeader":"Alpha","endsAtEpochMs":35000,"status":"CLOSED","winOutcome":"HIGH_BIDDER"}}`,
		// Contracts: contract 10 activates at base price 15; contract 11 at price 16 stays queued & is cancelled => queue premium >= 2!
		`{"tsMs":40000,"contracts":{"contracts":[{"contractId":10,"supplierId":1,"storeId":3,"quantityPerTick":20,"offeredPrice":15,"durationTicks":10,"startTick":2,"endTick":11,"status":"ACTIVE"},{"contractId":11,"supplierId":1,"storeId":3,"quantityPerTick":20,"offeredPrice":16,"durationTicks":10,"startTick":null,"endTick":12,"status":"QUEUED"}]}}`,
		`{"tsMs":41000,"contracts":{"contracts":[{"contractId":10,"supplierId":1,"storeId":3,"quantityPerTick":20,"offeredPrice":15,"durationTicks":10,"startTick":2,"endTick":11,"status":"ACTIVE"}],"cancelled":[11]}}`,
	}, "\n")

	_, priors := analyzeLog(strings.NewReader(jsonl))

	if priors.InitialQueuePremium < 2 {
		t.Fatalf("InitialQueuePremium = %d, want >= 2", priors.InitialQueuePremium)
	}
	if priors.AuctionShadeAdjust <= 0 {
		t.Fatalf("AuctionShadeAdjust = %.3f, want > 0 for high-bid round (med=55k / 100k)", priors.AuctionShadeAdjust)
	}
	if priors.SnipeWindowOffsetMs != -100 {
		t.Fatalf("SnipeWindowOffsetMs = %d, want -100 for fast snipers (med ~500ms)", priors.SnipeWindowOffsetMs)
	}
	whaleAgg := priors.RivalAggression["Whale"]
	passiveAgg := priors.RivalAggression["Passive"]
	if whaleAgg <= 1.0 || passiveAgg >= 0.5 || whaleAgg <= passiveAgg {
		t.Fatalf("unexpected RivalAggression: Whale=%.3f Passive=%.3f", whaleAgg, passiveAgg)
	}
}
