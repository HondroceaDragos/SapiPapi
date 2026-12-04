package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "game_store_state",
    uniqueConstraints = @UniqueConstraint(columnNames = {"game_id", "store_id"}))
public class GameStoreState {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "game_id", nullable = false)
    private Game game;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "store_id", nullable = false)
    private Store store;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "owner_id")
    private Team owner;

    @Column(name = "current_rating", nullable = false)
    private double currentRating;

    public Long getId() { return id; }
    public Game getGame() { return game; }
    public void setGame(Game game) { this.game = game; }
    public Store getStore() { return store; }
    public void setStore(Store store) { this.store = store; }
    public Team getOwner() { return owner; }
    public void setOwner(Team owner) { this.owner = owner; }
    public double getCurrentRating() { return currentRating; }
    public void setCurrentRating(double v) { this.currentRating = v; }
}
