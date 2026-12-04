package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "game_team_state",
    uniqueConstraints = @UniqueConstraint(columnNames = {"game_id", "team_id"}))
public class GameTeamState {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "game_id", nullable = false)
    private Game game;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "team_id", nullable = false)
    private Team team;

    @Column(nullable = false)
    private long balance;

    @Column(name = "total_revenue", nullable = false)
    private long totalRevenue;

    @Column(nullable = false)
    private boolean active;

    // Final result fields remain null until a completion snapshot is captured.
    @Column(name = "final_score")
    private Long finalScore;

    @Column(name = "inventory_value")
    private Long inventoryValue;

    @Column(name = "contract_refund_value")
    private Long contractRefundValue;

    @Column(name = "team_name", length = 100)
    private String teamName;

    @Column(name = "classification_status", length = 16)
    private String classificationStatus;

    @Column(name = "dsq_reason", length = 500)
    private String dsqReason;

    public Long getId() { return id; }
    public Game getGame() { return game; }
    public void setGame(Game game) { this.game = game; }
    public Team getTeam() { return team; }
    public void setTeam(Team team) { this.team = team; }
    public long getBalance() { return balance; }
    public void setBalance(long v) { this.balance = v; }
    public long getTotalRevenue() { return totalRevenue; }
    public void setTotalRevenue(long v) { this.totalRevenue = v; }
    public boolean isActive() { return active; }
    public void setActive(boolean v) { this.active = v; }
    public Long getFinalScore() { return finalScore; }
    public void setFinalScore(Long v) { this.finalScore = v; }
    public Long getInventoryValue() { return inventoryValue; }
    public void setInventoryValue(Long v) { this.inventoryValue = v; }
    public Long getContractRefundValue() { return contractRefundValue; }
    public void setContractRefundValue(Long v) { this.contractRefundValue = v; }
    public String getTeamName() { return teamName; }
    public void setTeamName(String v) { this.teamName = v; }
    public String getClassificationStatus() { return classificationStatus; }
    public void setClassificationStatus(String v) { this.classificationStatus = v; }
    public String getDsqReason() { return dsqReason; }
    public void setDsqReason(String v) { this.dsqReason = v; }
}
