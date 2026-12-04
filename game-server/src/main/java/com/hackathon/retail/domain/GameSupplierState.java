package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "game_supplier_state",
    uniqueConstraints = @UniqueConstraint(columnNames = {"game_id", "supplier_id"}))
public class GameSupplierState {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "game_id", nullable = false)
    private Game game;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "supplier_id", nullable = false)
    private Supplier supplier;

    @Column(name = "used_capacity", nullable = false)
    private int usedCapacity;

    public Long getId() { return id; }
    public Game getGame() { return game; }
    public void setGame(Game game) { this.game = game; }
    public Supplier getSupplier() { return supplier; }
    public void setSupplier(Supplier supplier) { this.supplier = supplier; }
    public int getUsedCapacity() { return usedCapacity; }
    public void setUsedCapacity(int v) { this.usedCapacity = v; }
}
