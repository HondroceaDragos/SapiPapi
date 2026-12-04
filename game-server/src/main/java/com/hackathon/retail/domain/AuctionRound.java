package com.hackathon.retail.domain;

import jakarta.persistence.*;
import java.time.Instant;

@Entity
@Table(name = "auction_round")
public class AuctionRound {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "store_id", nullable = false)
    private Store store;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "game_id")
    private Game game;
    @Enumerated(EnumType.STRING)
    @Column(nullable = false)
    private AuctionRoundStatus status;
    @Column(name = "start_time")
    private Instant startTime;
    @Column(name = "end_time")
    private Instant endTime;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "winner_team_id")
    private Team winnerTeam;
    @Column(name = "winning_bid")
    private Long winningBid;
    @Column(name = "win_outcome", length = 32)
    private String winOutcome;
    @Column(nullable = false)
    private boolean restricted;
    @Column(name = "batch_index")
    private Integer batchIndex;

    public Long getId() { return id; }
    public Store getStore() { return store; }
    public void setStore(Store store) { this.store = store; }
    public Game getGame() { return game; }
    public void setGame(Game game) { this.game = game; }
    public AuctionRoundStatus getStatus() { return status; }
    public void setStatus(AuctionRoundStatus status) { this.status = status; }
    public Instant getStartTime() { return startTime; }
    public void setStartTime(Instant startTime) { this.startTime = startTime; }
    public Instant getEndTime() { return endTime; }
    public void setEndTime(Instant endTime) { this.endTime = endTime; }
    public Team getWinnerTeam() { return winnerTeam; }
    public void setWinnerTeam(Team winnerTeam) { this.winnerTeam = winnerTeam; }
    public Long getWinningBid() { return winningBid; }
    public void setWinningBid(Long winningBid) { this.winningBid = winningBid; }
    public String getWinOutcome() { return winOutcome; }
    public void setWinOutcome(String winOutcome) { this.winOutcome = winOutcome; }
    public boolean isRestricted() { return restricted; }
    public void setRestricted(boolean restricted) { this.restricted = restricted; }
    public Integer getBatchIndex() { return batchIndex; }
    public void setBatchIndex(Integer batchIndex) { this.batchIndex = batchIndex; }
}
