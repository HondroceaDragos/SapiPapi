package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "supplier_contract")
public class SupplierContract {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "team_id", nullable = false)
    private Team team;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "supplier_id", nullable = false)
    private Supplier supplier;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "store_id", nullable = false)
    private Store store;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "game_id")
    private Game game;
    @Column(name = "quantity_per_tick", nullable = false)
    private int quantityPerTick;
    @Column(name = "offered_price", nullable = false)
    private long offeredPrice;
    @Column(name = "start_tick")
    private Long startTick;
    @Column(name = "end_tick", nullable = false)
    private long endTick;
    @Column(name = "duration_ticks", nullable = false)
    private int durationTicks;
    @Enumerated(EnumType.STRING)
    @Column(nullable = false)
    private ContractStatus status;
    @Column(name = "submitted_tick")
    private Long submittedTick;
    @Column(name = "cancelled_tick")
    private Long cancelledTick;

    public Long getId() { return id; }
    public Team getTeam() { return team; }
    public void setTeam(Team team) { this.team = team; }
    public Supplier getSupplier() { return supplier; }
    public void setSupplier(Supplier supplier) { this.supplier = supplier; }
    public Store getStore() { return store; }
    public void setStore(Store store) { this.store = store; }
    public Game getGame() { return game; }
    public void setGame(Game game) { this.game = game; }
    public int getQuantityPerTick() { return quantityPerTick; }
    public void setQuantityPerTick(int q) { this.quantityPerTick = q; }
    public long getOfferedPrice() { return offeredPrice; }
    public void setOfferedPrice(long p) { this.offeredPrice = p; }
    public Long getStartTick() { return startTick; }
    public void setStartTick(Long t) { this.startTick = t; }
    public long getEndTick() { return endTick; }
    public void setEndTick(long t) { this.endTick = t; }
    public int getDurationTicks() { return durationTicks; }
    public void setDurationTicks(int d) { this.durationTicks = d; }
    public ContractStatus getStatus() { return status; }
    public void setStatus(ContractStatus status) { this.status = status; }
    public Long getSubmittedTick() { return submittedTick; }
    public void setSubmittedTick(Long t) { this.submittedTick = t; }
    public Long getCancelledTick() { return cancelledTick; }
    public void setCancelledTick(Long t) { this.cancelledTick = t; }
}
