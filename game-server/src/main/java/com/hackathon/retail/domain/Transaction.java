package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "transaction_log")
public class Transaction {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @Column(nullable = false)
    private long tick;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "store_id", nullable = false)
    private Store store;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "zone_id", nullable = false)
    private Zone zone;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "game_id")
    private Game game;
    @Column(name = "items_sold", nullable = false)
    private int itemsSold;
    @Column(name = "items_demanded", nullable = false)
    private int itemsDemanded;
    @Column(nullable = false)
    private long revenue;

    public Long getId() { return id; }
    public long getTick() { return tick; }
    public void setTick(long tick) { this.tick = tick; }
    public Store getStore() { return store; }
    public void setStore(Store store) { this.store = store; }
    public Zone getZone() { return zone; }
    public void setZone(Zone zone) { this.zone = zone; }
    public Game getGame() { return game; }
    public void setGame(Game game) { this.game = game; }
    public int getItemsSold() { return itemsSold; }
    public void setItemsSold(int itemsSold) { this.itemsSold = itemsSold; }
    public int getItemsDemanded() { return itemsDemanded; }
    public void setItemsDemanded(int itemsDemanded) { this.itemsDemanded = itemsDemanded; }
    public long getRevenue() { return revenue; }
    public void setRevenue(long revenue) { this.revenue = revenue; }
}
