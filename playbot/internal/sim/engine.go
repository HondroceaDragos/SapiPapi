package sim

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
	"github.com/hackathon/playbot/internal/strategy"
)

// MatchConfig configures a simulated Spice Rush match (strictly SEQUENTIAL auctioning).
type MatchConfig struct {
	GameParams           strategy.GameParams
	StartingBalance      int64
	MaxStoresPerTeam     int
	RoundDurationSeconds int
	PollIntervalMs       int64
	BidCooldownMs        int64
	MinBid               int64
	MaxBid               int64
	PublicStoreVisible   bool
	ExposeQueuedDemand   bool
	Seed                 int64
}

// DefaultMatchConfig returns server-default settings (500 ticks, sequential, limited visibility).
func DefaultMatchConfig(seed int64) MatchConfig {
	gp := strategy.DefaultExprConfig().Game
	return MatchConfig{
		GameParams:           gp,
		StartingBalance:      100_000,
		MaxStoresPerTeam:     2,
		RoundDurationSeconds: 10,
		PollIntervalMs:       250,
		BidCooldownMs:        500,
		MinBid:               100,
		MaxBid:               1_000_000_000,
		PublicStoreVisible:   false,
		ExposeQueuedDemand:   false,
		Seed:                 seed,
	}
}

// Agent is implemented by any bot participating in a simulated match.
type Agent interface {
	Name() string
	Init(teamName string, state *game.State, ac strategy.ActionClient, cfg MatchConfig)
	OnStep(ctx context.Context)
}

// TeamResult holds exact final ScoringService results and diagnostics for one team.
type TeamResult struct {
	TeamName            string
	AgentKind           string
	FinalScore          int64
	Balance             int64
	InventoryValue      int64
	ContractRefundValue int64
	TotalRevenue        int64
	StoresWon           int
	DNQ                 bool
	Rank                int
	OverflowUnits       int
	StockoutTicks       int
	QueuedExpiredCount  int
	QueuedCancelledCost int64
	AuctionSpent        int64
}

// MatchResult holds the full sorted leaderboard and per-team diagnostics.
type MatchResult struct {
	MapName string
	Results []TeamResult
	ByTeam  map[string]TeamResult
}

type simStore struct {
	ID            int64
	Name          string
	ShelfCapacity int
	Rating        float64
	Owner         string
	Inventory     map[string]int   // "cat:tier" -> qty
	Pricing       map[string]int64 // "cat:tier" -> price
}

type simSupplier struct {
	ID              int64
	Name            string
	ProductCategory string
	QualityTier     string
	PricePerUnit    int64
	CapacityPerTick int
	UsedCapacity    int
}

type simContract struct {
	ID              int64
	TeamName        string
	SupplierID      int64
	StoreID         int64
	QuantityPerTick int
	OfferedPrice    int64
	DurationTicks   int
	SubmittedTick   int64
	StartTick       *int64
	EndTick         int64
	Status          string // QUEUED, ACTIVE, CANCELLED, EXPIRED
}

type simTeam struct {
	Name                string
	Agent               Agent
	State               *game.State
	Client              *simActionClient
	Balance             int64
	TotalRevenue        int64
	TotalContracts      int
	LiveContracts       int
	NextBidAllowedMs    int64
	OverflowUnits       int
	StockoutTicks       int
	QueuedExpiredCount  int
	QueuedCancelledCost int64
	AuctionSpent        int64
}

type Engine struct {
	m   *MapSpec
	cfg MatchConfig
	rng *rand.Rand

	phase         string
	tick          int64
	simTimeMs     int64
	nextContract  int64
	teams         []*simTeam
	teamByName    map[string]*simTeam
	stores        []*simStore
	storeByID     map[int64]*simStore
	suppliers     []*simSupplier
	supplierByID  map[int64]*simSupplier
	contracts     []*simContract
	contractByID  map[int64]*simContract
	activeRoundID int64
	activeRound   *client.AuctionEvent
}

// RunMatch runs a complete sequential-auction + playing match in memory and returns exact ScoringService results.
func RunMatch(m *MapSpec, cfg MatchConfig, agents []Agent) MatchResult {
	e := &Engine{
		m:            m,
		cfg:          cfg,
		rng:          rand.New(rand.NewSource(cfg.Seed)),
		phase:        "LOBBY",
		simTimeMs:    1_000_000,
		nextContract: 1,
		teamByName:   make(map[string]*simTeam, len(agents)),
		storeByID:    make(map[int64]*simStore, len(m.Stores)),
		supplierByID: make(map[int64]*simSupplier, len(m.Suppliers)),
		contractByID: make(map[int64]*simContract),
	}

	for _, st := range m.Stores {
		ss := &simStore{
			ID:            st.ID,
			Name:          st.Name,
			ShelfCapacity: st.ShelfCapacity,
			Rating:        3.0,
			Inventory:     make(map[string]int),
			Pricing:       make(map[string]int64),
		}
		e.stores = append(e.stores, ss)
		e.storeByID[ss.ID] = ss
	}
	for _, sup := range m.Suppliers {
		ss := &simSupplier{
			ID:              sup.ID,
			Name:            sup.Name,
			ProductCategory: sup.ProductCategory,
			QualityTier:     sup.QualityTier,
			PricePerUnit:    sup.PricePerUnit,
			CapacityPerTick: sup.CapacityPerTick,
		}
		e.suppliers = append(e.suppliers, ss)
		e.supplierByID[ss.ID] = ss
	}

	supDTOs := e.supplierDTOs()
	for i, ag := range agents {
		tName := fmt.Sprintf("Team-%02d-%s", i+1, ag.Name())
		gs := game.New(tName, cfg.StartingBalance, supDTOs)
		st := &simTeam{
			Name:    tName,
			Agent:   ag,
			State:   gs,
			Balance: cfg.StartingBalance,
		}
		st.Client = &simActionClient{engine: e, team: st}
		e.teams = append(e.teams, st)
		e.teamByName[tName] = st
		gs.ApplyGameState(e.gameStateInfo(st))
		ag.Init(tName, gs, st.Client, cfg)
	}

	ctx := context.Background()
	// LOBBY initialization step so agents fetch store details / shelf capacities.
	for _, t := range e.teams {
		t.Agent.OnStep(ctx)
	}

	// --- SEQUENTIAL AUCTION PHASE ---
	e.runSequentialAuction(ctx)

	// --- PLAYING PHASE ---
	e.phase = "PLAYING"
	// Broadcast initial Tick 0 state? Server starts at tick 1 on first simulationEngine.tick().
	for tick := int64(1); tick <= cfg.GameParams.PlayingTicks; tick++ {
		e.stepPlayingTick(ctx, tick)
	}

	e.phase = "FINISHED"
	return e.computeFinalResults()
}

func (e *Engine) runSequentialAuction(ctx context.Context) {
	e.phase = "AUCTION"
	// Shuffle store order using match seed (just like sequential auction order).
	order := make([]*simStore, len(e.stores))
	copy(order, e.stores)
	e.rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })

	roundDurMs := int64(e.cfg.RoundDurationSeconds) * 1000
	pollMs := e.cfg.PollIntervalMs
	if pollMs <= 0 {
		pollMs = 250
	}

	for idx, store := range order {
		roundID := int64(idx + 1)
		startMs := e.simTimeMs
		endsAtMs := startMs + roundDurMs

		var zoneNames []string
		for _, z := range e.m.Zones {
			for _, sid := range z.StoreIDs {
				if sid == store.ID {
					zoneNames = append(zoneNames, z.Name)
					break
				}
			}
		}
		sort.Strings(zoneNames)

		e.activeRoundID = roundID
		e.activeRound = &client.AuctionEvent{
			RoundId:       roundID,
			StoreName:     store.Name,
			ShelfCapacity: store.ShelfCapacity,
			EndsAtEpochMs: endsAtMs,
			Status:        "OPEN",
			ZoneNames:     zoneNames,
		}

		// Step through the round in pollMs increments (e.g. 250ms), randomizing agent
		// execution order per step to simulate fair network arrival ordering.
		perm := make([]int, len(e.teams))
		for i := range perm {
			perm[i] = i
		}
		for tMs := startMs; tMs < endsAtMs; tMs += pollMs {
			e.simTimeMs = tMs
			evCopy := *e.activeRound
			for _, t := range e.teams {
				t.State.Apply(client.Event{Auction: &evCopy})
			}
			e.rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
			for _, pi := range perm {
				e.teams[pi].Agent.OnStep(ctx)
			}
		}

		// Close sequential round.
		e.simTimeMs = endsAtMs
		e.activeRound.Status = "CLOSED"
		if e.activeRound.CurrentLeader != "" && e.activeRound.CurrentHighBid > 0 {
			winner := e.teamByName[e.activeRound.CurrentLeader]
			if winner != nil && winner.Balance >= e.activeRound.CurrentHighBid && e.ownedStoreCount(winner.Name) < e.cfg.MaxStoresPerTeam {
				winner.Balance -= e.activeRound.CurrentHighBid
				winner.AuctionSpent += e.activeRound.CurrentHighBid
				store.Owner = winner.Name
				e.activeRound.WinOutcome = "HIGH_BIDDER"
			} else {
				e.activeRound.WinOutcome = "NO_WINNER"
			}
		} else {
			e.activeRound.WinOutcome = "NO_BIDS"
		}

		closedCopy := *e.activeRound
		for _, t := range e.teams {
			t.State.Apply(client.Event{Auction: &closedCopy})
			if t.Name == store.Owner {
				t.State.ApplyTeamInfo(&client.TeamInfo{TeamName: t.Name, Balance: t.Balance})
			}
		}
		// Let winner set initial auction price if desired.
		if store.Owner != "" {
			if w := e.teamByName[store.Owner]; w != nil {
				w.Agent.OnStep(ctx)
			}
		}
		e.activeRound = nil
	}
}

func (e *Engine) stepPlayingTick(ctx context.Context, tick int64) {
	e.tick = tick

	// 1. processDeliveries (ACTIVE contracts)
	for _, c := range e.contracts {
		if c.Status != "ACTIVE" {
			continue
		}
		st := e.storeByID[c.StoreID]
		sup := e.supplierByID[c.SupplierID]
		used := e.storeUsedShelf(st)
		avail := st.ShelfCapacity - used
		toDeliver := c.QuantityPerTick
		if toDeliver > avail {
			if avail < 0 {
				avail = 0
			}
			overflow := toDeliver - avail
			if t := e.teamByName[c.TeamName]; t != nil {
				t.OverflowUnits += overflow
			}
			toDeliver = avail
		}
		if toDeliver > 0 {
			key := sup.ProductCategory + ":" + sup.QualityTier
			st.Inventory[key] += toDeliver
		}
	}

	// 2. processSupplierQueue (expire QUEUED if tick >= endTick; activate sorted by offeredPrice DESC, FIFO id ASC)
	bySup := make(map[int64][]*simContract)
	for _, c := range e.contracts {
		if c.Status != "QUEUED" {
			continue
		}
		if tick >= c.EndTick {
			c.Status = "EXPIRED"
			if t := e.teamByName[c.TeamName]; t != nil {
				t.LiveContracts--
				t.QueuedExpiredCount++
			}
			continue
		}
		bySup[c.SupplierID] = append(bySup[c.SupplierID], c)
	}
	for supID, list := range bySup {
		sup := e.supplierByID[supID]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].OfferedPrice != list[j].OfferedPrice {
				return list[i].OfferedPrice > list[j].OfferedPrice
			}
			return list[i].ID < list[j].ID
		})
		for _, c := range list {
			if sup.CapacityPerTick-sup.UsedCapacity >= c.QuantityPerTick {
				tVal := tick
				c.StartTick = &tVal
				c.Status = "ACTIVE"
				sup.UsedCapacity += c.QuantityPerTick
			}
		}
	}

	// 3. expireContracts (ACTIVE where tick >= endTick)
	for _, c := range e.contracts {
		if c.Status == "ACTIVE" && tick >= c.EndTick {
			c.Status = "EXPIRED"
			sup := e.supplierByID[c.SupplierID]
			sup.UsedCapacity -= c.QuantityPerTick
			if t := e.teamByName[c.TeamName]; t != nil {
				t.LiveContracts--
			}
		}
	}

	// 4. simulateShopping (exact Java SimulationEngine.java lines 348-560)
	e.simulateShopping()

	// 5. Broadcast events (if tick < PlayingTicks, let bots react; at tick == PlayingTicks, game is FINISHED)
	if tick >= e.cfg.GameParams.PlayingTicks {
		e.phase = "FINISHED"
	}
	e.broadcastTickEvents()

	if e.phase == "PLAYING" {
		// Randomize agent turn order each tick to model fair FIFO tie-breaking.
		perm := make([]int, len(e.teams))
		for i := range perm {
			perm[i] = i
		}
		e.rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
		for _, pi := range perm {
			e.teams[pi].Agent.OnStep(ctx)
		}
	}
}

func (e *Engine) simulateShopping() {
	gp := e.cfg.GameParams
	// Average wholesale cost per SKU.
	skuSum := make(map[string]int64)
	skuCnt := make(map[string]int)
	var skuKeys []string
	for _, s := range e.suppliers {
		k := s.ProductCategory + ":" + s.QualityTier
		if _, ok := skuCnt[k]; !ok {
			skuKeys = append(skuKeys, k)
		}
		skuSum[k] += s.PricePerUnit
		skuCnt[k]++
	}
	sort.Strings(skuKeys)
	wholesaleBySku := make(map[string]float64, len(skuKeys))
	for _, k := range skuKeys {
		wholesaleBySku[k] = float64(skuSum[k]) / float64(skuCnt[k])
	}

	type zoneTx struct {
		ZoneID     int64
		Store      *simStore
		Pool       int
		Demanded   int
		Sold       int
		Revenue    int64
	}
	type saleRec struct {
		ZoneID    int64
		Store     *simStore
		SKU       string
		Qty       int
		UnitPrice int64
	}

	var allSales []saleRec
	demandByStore := make(map[*simStore][]*zoneTx)

	for _, z := range e.m.Zones {
		var owned []*simStore
		var totalRating float64
		for _, sid := range z.StoreIDs {
			st := e.storeByID[sid]
			if st.Owner != "" {
				owned = append(owned, st)
				totalRating += st.Rating
			}
		}
		if len(owned) == 0 {
			continue
		}
		for _, st := range owned {
			var customers int
			if totalRating > 0 {
				customers = int(math.Floor(float64(z.Population)*st.Rating/totalRating + 0.5))
			} else {
				customers = z.Population / len(owned)
			}
			pool := int(math.Floor(float64(customers)*gp.DemandPerCustomer + 0.5))
			tx := &zoneTx{ZoneID: z.ID, Store: st, Pool: pool}
			demandByStore[st] = append(demandByStore[st], tx)
		}
	}

	demandBook := make(map[*simStore][2]int)
	for st, txs := range demandByStore {
		sort.Slice(txs, func(i, j int) bool { return txs[i].ZoneID < txs[j].ZoneID })
		n := len(txs)
		remaining := make([]int, n)
		willingTotal := make([]int, n)
		for i, tx := range txs {
			remaining[i] = tx.Pool
		}

		for _, sku := range skuKeys {
			price := st.Pricing[sku] // 0 if unset
			wh := wholesaleBySku[sku]
			frac := 1.0
			if wh > 0 && gp.DemandElasticityK > 0 {
				frac = math.Max(0.0, 1.0-float64(price)/(gp.DemandElasticityK*wh))
			}
			demand := make([]int, n)
			for i, tx := range txs {
				w := int(math.Floor(float64(tx.Pool)*frac + 0.5))
				willingTotal[i] += w
				if w < remaining[i] {
					demand[i] = w
				} else {
					demand[i] = remaining[i]
				}
			}
			stock := st.Inventory[sku]
			if stock <= 0 {
				continue
			}
			alloc := strategy.AllocateStock(stock, demand)
			sold := 0
			for i, take := range alloc {
				if take == 0 {
					continue
				}
				allSales = append(allSales, saleRec{ZoneID: txs[i].ZoneID, Store: st, SKU: sku, Qty: take, UnitPrice: price})
				remaining[i] -= take
				sold += take
				txs[i].Sold += take
				if price > 0 {
					txs[i].Revenue += price * int64(take)
				}
			}
			if sold > 0 {
				st.Inventory[sku] -= sold
			}
		}

		var book [2]int
		for i, tx := range txs {
			dem := willingTotal[i]
			if dem > tx.Pool {
				dem = tx.Pool
			}
			tx.Demanded = dem
			book[0] += dem
			book[1] += tx.Sold
			if tx.Revenue > 0 {
				if t := e.teamByName[st.Owner]; t != nil {
					t.Balance += tx.Revenue
					t.TotalRevenue += tx.Revenue
				}
			}
		}
		if book[0] > 0 && book[1] < book[0] {
			if t := e.teamByName[st.Owner]; t != nil {
				t.StockoutTicks++
			}
		}
		demandBook[st] = book
	}

	// updateRatings
	priceDeltas := make(map[*simStore]float64)
	salesByZone := make(map[int64][]saleRec)
	for _, s := range allSales {
		salesByZone[s.ZoneID] = append(salesByZone[s.ZoneID], s)
	}
	for _, zSales := range salesByZone {
		// computeZoneAveragePrices per SKU
		bySku := make(map[string][]saleRec)
		for _, s := range zSales {
			bySku[s.SKU] = append(bySku[s.SKU], s)
		}
		avgBySku := make(map[string]float64)
		for sku, list := range bySku {
			distinctStores := make(map[int64]bool)
			var units int64
			var val float64
			for _, s := range list {
				distinctStores[s.Store.ID] = true
				units += int64(s.Qty)
				val += float64(s.UnitPrice) * float64(s.Qty)
			}
			if len(distinctStores) >= 2 && units > 0 {
				avgBySku[sku] = val / float64(units)
			}
		}
		for _, s := range zSales {
			avg, ok := avgBySku[s.SKU]
			if !ok || avg == 0 {
				continue
			}
			diff := (avg - float64(s.UnitPrice)) / avg
			totalSold := demandBook[s.Store][1]
			if totalSold > 0 {
				weight := float64(s.Qty) / float64(totalSold)
				priceDeltas[s.Store] += weight * diff * gp.RatingDeltaScale
			}
		}
	}

	for st, book := range demandBook {
		delta := strategy.ComputeFulfillmentDelta(book[0], book[1], gp) + priceDeltas[st]
		newR := st.Rating + delta
		if newR < 1.0 {
			newR = 1.0
		}
		if newR > 5.0 {
			newR = 5.0
		}
		st.Rating = newR
	}
}

func (e *Engine) broadcastTickEvents() {
	lb := e.computeLeaderboardEntries()
	tickEv := &client.TickEvent{Tick: e.tick, Phase: e.phase, Leaderboard: lb}

	zoneStats := make([]client.ZoneStat, 0, len(e.m.Zones))
	for _, z := range e.m.Zones {
		stStats := make([]client.StoreStat, 0, len(z.StoreIDs))
		for _, sid := range z.StoreIDs {
			st := e.storeByID[sid]
			stStats = append(stStats, client.StoreStat{
				StoreId:   st.ID,
				StoreName: st.Name,
				Rating:    st.Rating,
				OwnerTeam: st.Owner,
			})
		}
		zoneStats = append(zoneStats, client.ZoneStat{
			ZoneId:     z.ID,
			ZoneName:   z.Name,
			Population: z.Population,
			Stores:     stStats,
		})
	}
	zsEv := &client.ZoneStatsEvent{Zones: zoneStats}
	supDTOs := e.supplierDTOs()

	for _, t := range e.teams {
		t.State.ApplySuppliers(supDTOs)
		t.State.Apply(client.Event{Tick: tickEv})
		t.State.Apply(client.Event{ZoneStats: zsEv})

		var myStores []client.StoreState
		for _, st := range e.stores {
			if st.Owner != t.Name {
				continue
			}
			var invItems []client.InventoryItem
			used := 0
			for k, q := range st.Inventory {
				if q <= 0 {
					continue
				}
				used += q
				// split "cat:tier"
				cat, tier := splitSKU(k)
				invItems = append(invItems, client.InventoryItem{ProductCategory: cat, QualityTier: tier, Quantity: q})
			}
			myStores = append(myStores, client.StoreState{
				StoreId:        st.ID,
				StoreName:      st.Name,
				Rating:         st.Rating,
				ShelfCapacity:  st.ShelfCapacity,
				UsedShelfSpace: used,
				Inventory:      invItems,
			})
		}
		t.State.Apply(client.Event{Market: &client.MarketEvent{Stores: myStores}})

		var myContracts []client.ContractState
		var expiredIDs, cancelledIDs []int64
		for _, c := range e.contracts {
			if c.TeamName != t.Name {
				continue
			}
			switch c.Status {
			case "QUEUED", "ACTIVE":
				sup := e.supplierByID[c.SupplierID]
				var stPtr *int64
				if c.StartTick != nil {
					v := *c.StartTick
					stPtr = &v
				}
				myContracts = append(myContracts, client.ContractState{
					ContractId:      c.ID,
					SupplierId:      c.SupplierID,
					SupplierName:    sup.Name,
					StoreId:         c.StoreID,
					QuantityPerTick: c.QuantityPerTick,
					OfferedPrice:    c.OfferedPrice,
					DurationTicks:   c.DurationTicks,
					StartTick:       stPtr,
					EndTick:         c.EndTick,
					Status:          c.Status,
				})
			case "EXPIRED":
				expiredIDs = append(expiredIDs, c.ID)
			case "CANCELLED":
				cancelledIDs = append(cancelledIDs, c.ID)
			}
		}
		t.State.Apply(client.Event{Contracts: &client.ContractsEvent{
			Contracts: myContracts,
			Expired:   expiredIDs,
			Cancelled: cancelledIDs,
		}})
	}
}

func (e *Engine) computeTeamScore(t *simTeam) (finalScore, invVal, refundVal int64) {
	minCostBySKU := make(map[string]int64)
	for _, s := range e.suppliers {
		k := s.ProductCategory + ":" + s.QualityTier
		if cur, ok := minCostBySKU[k]; !ok || s.PricePerUnit < cur {
			minCostBySKU[k] = s.PricePerUnit
		}
	}
	for _, st := range e.stores {
		if st.Owner != t.Name {
			continue
		}
		for k, q := range st.Inventory {
			if q > 0 {
				invVal += minCostBySKU[k] * int64(q)
			}
		}
	}
	for _, c := range e.contracts {
		if c.TeamName != t.Name || (c.Status != "QUEUED" && c.Status != "ACTIVE") {
			continue
		}
		refundVal += strategy.ContractRefund(c.OfferedPrice, c.QuantityPerTick, c.DurationTicks, c.StartTick, c.EndTick, e.tick, e.cfg.GameParams.ContractCancelPenaltyPercent)
	}
	finalScore = t.Balance + invVal + refundVal
	return finalScore, invVal, refundVal
}

func (e *Engine) computeLeaderboardEntries() []client.LeaderboardEntry {
	out := make([]client.LeaderboardEntry, 0, len(e.teams))
	for _, t := range e.teams {
		sc, _, _ := e.computeTeamScore(t)
		out = append(out, client.LeaderboardEntry{
			TeamName:     t.Name,
			Score:        sc,
			Balance:      t.Balance,
			TotalRevenue: t.TotalRevenue,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

func (e *Engine) computeFinalResults() MatchResult {
	res := make([]TeamResult, 0, len(e.teams))
	for _, t := range e.teams {
		sc, iv, rv := e.computeTeamScore(t)
		won := e.ownedStoreCount(t.Name)
		res = append(res, TeamResult{
			TeamName:            t.Name,
			AgentKind:           t.Agent.Name(),
			FinalScore:          sc,
			Balance:             t.Balance,
			InventoryValue:      iv,
			ContractRefundValue: rv,
			TotalRevenue:        t.TotalRevenue,
			StoresWon:           won,
			DNQ:                 won == 0,
			OverflowUnits:       t.OverflowUnits,
			StockoutTicks:       t.StockoutTicks,
			QueuedExpiredCount:  t.QueuedExpiredCount,
			QueuedCancelledCost: t.QueuedCancelledCost,
			AuctionSpent:        t.AuctionSpent,
		})
	}
	// Official ranking: non-DNQ ahead of DNQ, then FinalScore DESC.
	sort.Slice(res, func(i, j int) bool {
		if res[i].DNQ != res[j].DNQ {
			return !res[i].DNQ
		}
		return res[i].FinalScore > res[j].FinalScore
	})
	byTeam := make(map[string]TeamResult, len(res))
	for i := range res {
		res[i].Rank = i + 1
		byTeam[res[i].TeamName] = res[i]
	}
	return MatchResult{MapName: e.m.Name, Results: res, ByTeam: byTeam}
}

func (e *Engine) ownedStoreCount(teamName string) int {
	n := 0
	for _, st := range e.stores {
		if st.Owner == teamName {
			n++
		}
	}
	return n
}

func (e *Engine) storeUsedShelf(st *simStore) int {
	sum := 0
	for _, q := range st.Inventory {
		sum += q
	}
	return sum
}

func (e *Engine) supplierDTOs() []client.Supplier {
	out := make([]client.Supplier, 0, len(e.suppliers))
	for _, s := range e.suppliers {
		out = append(out, client.Supplier{
			Id:              s.ID,
			Name:            s.Name,
			ProductCategory: s.ProductCategory,
			QualityTier:     s.QualityTier,
			PricePerUnit:    s.PricePerUnit,
			CapacityPerTick: s.CapacityPerTick,
			UsedCapacity:    s.UsedCapacity,
		})
	}
	return out
}

func (e *Engine) gameStateInfo(viewer *simTeam) *client.GameStateInfo {
	disp := make(map[string]string, len(e.teams))
	for _, t := range e.teams {
		disp[t.Name] = t.Name
	}
	stores := make([]client.StoreSummary, 0, len(e.stores))
	for _, st := range e.stores {
		var pricing []client.StorePrice
		if e.cfg.PublicStoreVisible || st.Owner == viewer.Name {
			for k, p := range st.Pricing {
				cat, tier := splitSKU(k)
				pricing = append(pricing, client.StorePrice{ProductCategory: cat, QualityTier: tier, Price: p})
			}
		}
		stores = append(stores, client.StoreSummary{
			Id:      st.ID,
			Name:    st.Name,
			Rating:  st.Rating,
			Owner:   st.Owner,
			Pricing: pricing,
		})
	}
	zones := make([]client.ZoneSummary, 0, len(e.m.Zones))
	for _, z := range e.m.Zones {
		zones = append(zones, client.ZoneSummary{
			Id:         z.ID,
			Name:       z.Name,
			Population: z.Population,
			StoreIds:   append([]int64{}, z.StoreIDs...),
		})
	}
	return &client.GameStateInfo{
		Phase: e.phase,
		Tick:  e.tick,
		AuctionSettings: &client.AuctionSettings{
			StartingBalance:      e.cfg.StartingBalance,
			RoundDurationSeconds: e.cfg.RoundDurationSeconds,
			PollIntervalMs:       e.cfg.PollIntervalMs,
			BidCooldownMs:        e.cfg.BidCooldownMs,
			MaxStoresPerTeam:     e.cfg.MaxStoresPerTeam,
			MinBid:               e.cfg.MinBid,
			MaxBid:               e.cfg.MaxBid,
		},
		TeamDisplayNames: disp,
		Stores:           stores,
		Zones:            zones,
	}
}

func splitSKU(k string) (string, string) {
	for i := 0; i < len(k); i++ {
		if k[i] == ':' {
			return k[:i], k[i+1:]
		}
	}
	return k, "STANDARD"
}

// simActionClient implements strategy.ActionClient directly against the in-memory Engine.
type simActionClient struct {
	engine *Engine
	team   *simTeam
}

func (c *simActionClient) PlaceBid(_ context.Context, roundId, amount int64) error {
	e := c.engine
	if e.phase != "AUCTION" || e.activeRound == nil || e.activeRound.RoundId != roundId {
		return &client.APIError{StatusCode: 409, Code: "ROUND_CLOSED", Message: "round not open"}
	}
	if e.simTimeMs < c.team.NextBidAllowedMs {
		return &client.APIError{StatusCode: 429, Code: "BID_RATE_LIMITED", RetryAfterMs: c.team.NextBidAllowedMs - e.simTimeMs}
	}
	// Server charges cooldown on every admitted bid attempt!
	c.team.NextBidAllowedMs = e.simTimeMs + e.cfg.BidCooldownMs
	if e.ownedStoreCount(c.team.Name) >= e.cfg.MaxStoresPerTeam {
		return &client.APIError{StatusCode: 400, Code: "MAX_STORES_REACHED", Message: "max stores reached"}
	}
	if amount < e.cfg.MinBid || amount > e.cfg.MaxBid || amount > c.team.Balance {
		return &client.APIError{StatusCode: 400, Code: "INVALID_BID", Message: "bid out of range or unaffordable"}
	}
	if amount <= e.activeRound.CurrentHighBid {
		return &client.APIError{StatusCode: 400, Code: "BID_TOO_LOW", Message: "bid too low"}
	}
	e.activeRound.CurrentHighBid = amount
	e.activeRound.CurrentLeader = c.team.Name
	return nil
}

func (c *simActionClient) SubmitContract(_ context.Context, req client.ContractRequest) error {
	e := c.engine
	if e.phase != "PLAYING" {
		return &client.APIError{StatusCode: 409, Code: "WRONG_PHASE", Message: "not playing"}
	}
	sup, ok := e.supplierByID[req.SupplierId]
	if !ok {
		return &client.APIError{StatusCode: 400, Message: "supplier not found"}
	}
	st, ok := e.storeByID[req.StoreId]
	if !ok || st.Owner != c.team.Name {
		return &client.APIError{StatusCode: 400, Message: "store not owned"}
	}
	if req.OfferedPrice < sup.PricePerUnit || req.QuantityPerTick <= 0 || req.QuantityPerTick > sup.CapacityPerTick || req.DurationTicks <= 0 {
		return &client.APIError{StatusCode: 400, Message: "invalid contract params"}
	}
	gp := e.cfg.GameParams
	fracCap := int(math.Floor(float64(gp.PlayingTicks) * gp.MaxContractDurationFraction))
	maxDur := max(1, min(int(gp.PlayingTicks), fracCap))
	if req.DurationTicks > maxDur {
		return &client.APIError{StatusCode: 400, Message: fmt.Sprintf("Contract duration must not exceed the limit of %d ticks", maxDur)}
	}
	if c.team.TotalContracts >= gp.MaxTotalContracts || c.team.LiveContracts >= gp.MaxLiveContracts {
		return &client.APIError{StatusCode: 429, Code: "CONTRACT_LIMIT", Message: "contract budget exhausted"}
	}
	totalCost := req.OfferedPrice * int64(req.QuantityPerTick) * int64(req.DurationTicks)
	if totalCost > c.team.Balance {
		return &client.APIError{StatusCode: 400, Message: fmt.Sprintf("Insufficient balance: need %d", totalCost)}
	}
	c.team.Balance -= totalCost
	c.team.TotalContracts++
	c.team.LiveContracts++
	sc := &simContract{
		ID:              e.nextContract,
		TeamName:        c.team.Name,
		SupplierID:      req.SupplierId,
		StoreID:         req.StoreId,
		QuantityPerTick: req.QuantityPerTick,
		OfferedPrice:    req.OfferedPrice,
		DurationTicks:   req.DurationTicks,
		SubmittedTick:   e.tick,
		EndTick:         e.tick + int64(req.DurationTicks),
		Status:          "QUEUED",
	}
	e.nextContract++
	e.contracts = append(e.contracts, sc)
	e.contractByID[sc.ID] = sc
	return nil
}

func (c *simActionClient) CancelContract(_ context.Context, contractId int64) error {
	e := c.engine
	sc, ok := e.contractByID[contractId]
	if !ok || sc.TeamName != c.team.Name || (sc.Status != "QUEUED" && sc.Status != "ACTIVE") {
		return &client.APIError{StatusCode: 400, Message: "cannot cancel contract"}
	}
	wasQueued := sc.StartTick == nil
	sc.Status = "CANCELLED"
	c.team.LiveContracts--
	refund := strategy.ContractRefund(sc.OfferedPrice, sc.QuantityPerTick, sc.DurationTicks, sc.StartTick, sc.EndTick, e.tick, e.cfg.GameParams.ContractCancelPenaltyPercent)
	c.team.Balance += refund
	if wasQueued {
		origCost := sc.OfferedPrice * int64(sc.QuantityPerTick) * int64(sc.DurationTicks)
		c.team.QueuedCancelledCost += origCost - refund
	} else {
		sup := e.supplierByID[sc.SupplierID]
		sup.UsedCapacity -= sc.QuantityPerTick
	}
	return nil
}

func (c *simActionClient) SetPricing(_ context.Context, storeId int64, req client.PricingRequest) error {
	st, ok := c.engine.storeByID[storeId]
	if !ok || st.Owner != c.team.Name {
		return &client.APIError{StatusCode: 400, Message: "store not owned"}
	}
	st.Pricing[req.ProductCategory+":"+req.QualityTier] = req.Price
	return nil
}

func (c *simActionClient) GetStore(_ context.Context, storeId int64) (*client.StoreDetail, error) {
	st, ok := c.engine.storeByID[storeId]
	if !ok {
		return nil, &client.APIError{StatusCode: 404, Message: "store not found"}
	}
	return &client.StoreDetail{
		Id:            st.ID,
		Name:          st.Name,
		Rating:        st.Rating,
		ShelfCapacity: st.ShelfCapacity,
		Owner:         st.Owner,
	}, nil
}

func (c *simActionClient) GetSuppliers(_ context.Context) ([]client.Supplier, error) {
	return c.engine.supplierDTOs(), nil
}

func (c *simActionClient) ServerNowMs() int64           { return c.engine.simTimeMs }
func (c *simActionClient) RTTMs() int64                 { return 20 }
func (c *simActionClient) RTTJitterMs() int64           { return 0 }
func (c *simActionClient) BidCooldownMs() int64         { return c.engine.cfg.BidCooldownMs }
func (c *simActionClient) CanBidNow() bool              { return c.engine.simTimeMs >= c.team.NextBidAllowedMs }
func (c *simActionClient) ObserveRoundOpen(_ int64, _ int) {}
