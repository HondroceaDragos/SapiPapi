package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "supplier")
public class Supplier {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @Column(nullable = false)
    private String name;
    @Column(name = "product_category", nullable = false)
    private String productCategory;
    @Column(name = "quality_tier", nullable = false)
    private String qualityTier;
    @Column(name = "price_per_unit", nullable = false)
    private long pricePerUnit;
    @Column(name = "capacity_per_tick", nullable = false)
    private int capacityPerTick;
    @Column(name = "used_capacity", nullable = false)
    private int usedCapacity;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "map_id")
    private GameMap map;

    public Long getId() { return id; }
    public String getName() { return name; }
    public void setName(String name) { this.name = name; }
    public String getProductCategory() { return productCategory; }
    public void setProductCategory(String c) { this.productCategory = c; }
    public String getQualityTier() { return qualityTier; }
    public void setQualityTier(String t) { this.qualityTier = t; }
    public long getPricePerUnit() { return pricePerUnit; }
    public void setPricePerUnit(long p) { this.pricePerUnit = p; }
    public int getCapacityPerTick() { return capacityPerTick; }
    public void setCapacityPerTick(int c) { this.capacityPerTick = c; }
    public int getUsedCapacity() { return usedCapacity; }
    public void setUsedCapacity(int c) { this.usedCapacity = c; }
    public int getRemainingCapacity() { return capacityPerTick - usedCapacity; }
    public GameMap getMap() { return map; }
    public void setMap(GameMap map) { this.map = map; }
}
