// Package game holds the bot's current understanding of the game world.
// It is shared between two goroutines (SSE reader and strategy), so all
// access is protected by a sync.RWMutex.
//
// sync.RWMutex allows multiple concurrent readers (RLock) or one exclusive
// writer (Lock). The SSE goroutine writes; the strategy goroutine reads.
package game

import (
	"sync"

	"github.com/hackathon/playbot/internal/client"
)

// State holds everything the bot knows about the current game.
type State struct {
	// mu protects all fields below. Unexported fields are package-private in Go.
	mu sync.RWMutex

	Phase          string
	Tick           int64
	Balance        int64                       // from leaderboard in TickEvent, matched by team name
	MyStores       []client.StoreState         // from MarketEvent — only this team's stores
	Contracts      []client.ContractState      // from ContractsEvent — only this team's contracts
	Leaderboard    []client.LeaderboardEntry
	ActiveAuctions map[int64]*client.AuctionEvent // keyed by roundId; nil entry = round closed
	Suppliers      []client.Supplier              // set once at startup, never changes
	TeamName       string                         // set once at startup from the api key lookup
	WonStores      int                            // rounds where we are/were the leader (auction wins)
}

// New creates a State pre-populated with the static supplier list and team name.
func New(teamName string, balance int64, suppliers []client.Supplier) *State {
	return &State{
		TeamName:       teamName,
		Balance:        balance,
		Suppliers:      suppliers,
		ActiveAuctions: make(map[int64]*client.AuctionEvent),
	}
}

// Apply updates the state based on a received SSE event.
// This is called by the SSE goroutine under a write lock.
func (s *State) Apply(ev client.Event) {
	// Lock() acquires an exclusive write lock. Unlock() releases it.
	// 'defer' ensures Unlock() runs even if the function panics.
	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case ev.Tick != nil:
		s.Phase = ev.Tick.Phase
		s.Tick = ev.Tick.Tick
		s.Leaderboard = ev.Tick.Leaderboard
		// Update our balance from the leaderboard entry matching our team name
		for _, e := range ev.Tick.Leaderboard {
			if e.TeamName == s.TeamName {
				s.Balance = e.Balance
				break
			}
		}
	case ev.Market != nil:
		s.MyStores = ev.Market.Stores
	case ev.Contracts != nil:
		s.Contracts = ev.Contracts.Contracts
	case ev.Auction != nil:
		a := ev.Auction
		if a.Status == "CLOSED" {
			delete(s.ActiveAuctions, a.RoundId)
		} else {
			// Track stores we've won: if we become leader on a new round, increment.
			if a.CurrentLeader == s.TeamName {
				if _, alreadySeen := s.ActiveAuctions[a.RoundId]; !alreadySeen {
					s.WonStores++
				} else if s.ActiveAuctions[a.RoundId].CurrentLeader != s.TeamName {
					s.WonStores++
				}
			}
			s.ActiveAuctions[a.RoundId] = a
		}
		s.Phase = "AUCTION"
	case ev.ZoneStats != nil:
		// Zone stats are public info; the bot doesn't currently use them.
		// They're received and ignored — a smarter bot could use zone
		// population data to decide which stores are most valuable.
	}
}

// Snapshot returns a consistent copy of the state for the strategy to read.
// Copying avoids holding the read lock during slow strategy logic.
func (s *State) Snapshot() Snapshot {
	// RLock() acquires a shared read lock — multiple goroutines can hold it simultaneously.
	s.mu.RLock()
	defer s.mu.RUnlock()

	auctions := make(map[int64]*client.AuctionEvent, len(s.ActiveAuctions))
	for k, v := range s.ActiveAuctions {
		auctions[k] = v
	}

	return Snapshot{
		Phase:          s.Phase,
		Tick:           s.Tick,
		Balance:        s.Balance,
		TeamName:       s.TeamName,
		WonStores:      s.WonStores,
		MyStores:       append([]client.StoreState{}, s.MyStores...),
		Contracts:      append([]client.ContractState{}, s.Contracts...),
		Leaderboard:    append([]client.LeaderboardEntry{}, s.Leaderboard...),
		ActiveAuctions: auctions,
		Suppliers:      s.Suppliers, // never mutated after startup
	}
}

// Snapshot is an immutable point-in-time copy of the game state.
// The strategy works from a Snapshot so it never needs to hold a lock.
type Snapshot struct {
	Phase          string
	Tick           int64
	Balance        int64
	TeamName       string
	WonStores      int
	MyStores       []client.StoreState
	Contracts      []client.ContractState
	Leaderboard    []client.LeaderboardEntry
	ActiveAuctions map[int64]*client.AuctionEvent
	Suppliers      []client.Supplier
}
