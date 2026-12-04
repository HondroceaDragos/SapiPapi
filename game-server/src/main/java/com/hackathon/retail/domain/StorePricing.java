package com.hackathon.retail.domain;

import jakarta.persistence.*;

@Entity
@Table(name = "store_pricing",
    uniqueConstraints = @UniqueConstraint(columnNames = {"store_id","product_category","quality_tier"}))
public class StorePricing {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @ManyToOne(fetch = FetchType.LAZY) @JoinColumn(name = "store_id", nullable = false)
    private Store store;
    @Column(name = "product_category", nullable = false)
    private String productCategory;
    @Column(name = "quality_tier", nullable = false)
    private String qualityTier;
    @Column(nullable = false)
    private long price;

    public Long getId() { return id; }
    public Store getStore() { return store; }
    public void setStore(Store store) { this.store = store; }
    public String getProductCategory() { return productCategory; }
    public void setProductCategory(String c) { this.productCategory = c; }
    public String getQualityTier() { return qualityTier; }
    public void setQualityTier(String t) { this.qualityTier = t; }
    public long getPrice() { return price; }
    public void setPrice(long price) { this.price = price; }
}
