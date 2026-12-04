package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "store")
public class Store {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @Column(nullable = false, unique = true)
    private String name;
    @Column(name = "shelf_capacity", nullable = false)
    private int shelfCapacity;
    @Column(name = "current_rating", nullable = false)
    private double currentRating;
    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "owner_id")
    private Team owner;

    public Long getId() { return id; }
    public String getName() { return name; }
    public void setName(String name) { this.name = name; }
    public int getShelfCapacity() { return shelfCapacity; }
    public void setShelfCapacity(int shelfCapacity) { this.shelfCapacity = shelfCapacity; }
    public double getCurrentRating() { return currentRating; }
    public void setCurrentRating(double currentRating) { this.currentRating = currentRating; }
    public Team getOwner() { return owner; }
    public void setOwner(Team owner) { this.owner = owner; }
}
