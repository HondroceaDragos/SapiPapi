package com.hackathon.retail.domain;

import jakarta.persistence.*;
import java.time.Instant;

@Entity
@Table(name = "auction_bid")
public class AuctionBid {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "round_id", nullable = false)
    private AuctionRound round;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "team_id", nullable = false)
    private Team team;
    @Column(nullable = false)
    private long amount;
    @Column(nullable = false)
    private Instant timestamp;

    public Long getId() { return id; }
    public AuctionRound getRound() { return round; }
    public void setRound(AuctionRound round) { this.round = round; }
    public Team getTeam() { return team; }
    public void setTeam(Team team) { this.team = team; }
    public long getAmount() { return amount; }
    public void setAmount(long amount) { this.amount = amount; }
    public Instant getTimestamp() { return timestamp; }
    public void setTimestamp(Instant timestamp) { this.timestamp = timestamp; }
}
