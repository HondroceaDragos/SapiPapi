package com.hackathon.retail.domain;

import jakarta.persistence.*;
import com.hackathon.retail.config.ApiKeyHasher;
import com.hackathon.retail.config.CredentialPolicy;
import com.fasterxml.jackson.annotation.JsonIgnore;

@Entity
@Table(name = "team")
public class Team {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;
    @Column(nullable = false, unique = true)
    private String name;
    @Column(name = "display_name", length = 160)
    private String displayName;
    @Column(name = "api_key_hash", length = 64, nullable = false, unique = true)
    private String apiKeyHash;
    @Column(name = "api_key_production_safe", nullable = false)
    private boolean apiKeyProductionSafe;
    @Column(nullable = false)
    private long balance;
    @Column(nullable = false)
    private long totalRevenue;
    @Column(nullable = false)
    private boolean active;

    public Long getId() { return id; }
    public String getName() { return name; }
    public void setName(String name) { this.name = name; }
    public String getDisplayName() { return displayName == null ? name : displayName; }
    public void setDisplayName(String displayName) { this.displayName = displayName; }
    @JsonIgnore public String getApiKeyHash() { return apiKeyHash; }
    @JsonIgnore public boolean isApiKeyProductionSafe() { return apiKeyProductionSafe; }
    /** Accepts a transient credential; the entity retains only its digest and validation status. */
    public void setApiKey(String apiKey) {
        apiKeyHash = ApiKeyHasher.hash(apiKey);
        try { CredentialPolicy.requireTeamKey(apiKey); apiKeyProductionSafe = true; }
        catch (IllegalStateException weak) { apiKeyProductionSafe = false; }
    }
    public long getBalance() { return balance; }
    public void setBalance(long balance) { this.balance = balance; }
    public long getTotalRevenue() { return totalRevenue; }
    public void setTotalRevenue(long totalRevenue) { this.totalRevenue = totalRevenue; }
    public boolean isActive() { return active; }
    public void setActive(boolean active) { this.active = active; }
}
