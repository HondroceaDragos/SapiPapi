package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "shelf_inventory",
    uniqueConstraints = @UniqueConstraint(columnNames = {"store_id","product_category","quality_tier"}))
public class ShelfInventory {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "store_id", nullable = false)
    private Store store;
    @Column(name = "product_category", nullable = false)
    private String productCategory;
    @Column(name = "quality_tier", nullable = false)
    private String qualityTier;
    @Column(nullable = false)
    private int quantity;

    public Long getId() { return id; }
    public Store getStore() { return store; }
    public void setStore(Store store) { this.store = store; }
    public String getProductCategory() { return productCategory; }
    public void setProductCategory(String c) { this.productCategory = c; }
    public String getQualityTier() { return qualityTier; }
    public void setQualityTier(String t) { this.qualityTier = t; }
    public int getQuantity() { return quantity; }
    public void setQuantity(int quantity) { this.quantity = quantity; }
}
