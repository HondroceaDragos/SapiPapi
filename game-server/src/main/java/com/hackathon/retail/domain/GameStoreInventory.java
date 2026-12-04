package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "game_store_inventory",
    uniqueConstraints = @UniqueConstraint(columnNames = {"game_id", "store_id", "product_category", "quality_tier"}))
public class GameStoreInventory {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "game_id", nullable = false)
    private Game game;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "store_id", nullable = false)
    private Store store;

    @Column(name = "product_category", nullable = false)
    private String productCategory;

    @Column(name = "quality_tier", nullable = false)
    private String qualityTier;

    @Column(nullable = false)
    private int quantity;

    public Long getId() { return id; }
    public Game getGame() { return game; }
    public void setGame(Game game) { this.game = game; }
    public Store getStore() { return store; }
    public void setStore(Store store) { this.store = store; }
    public String getProductCategory() { return productCategory; }
    public void setProductCategory(String productCategory) { this.productCategory = productCategory; }
    public String getQualityTier() { return qualityTier; }
    public void setQualityTier(String qualityTier) { this.qualityTier = qualityTier; }
    public int getQuantity() { return quantity; }
    public void setQuantity(int quantity) { this.quantity = quantity; }
}
