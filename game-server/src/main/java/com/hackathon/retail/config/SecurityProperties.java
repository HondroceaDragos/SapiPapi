package com.hackathon.retail.config;

import jakarta.validation.constraints.Max;
import jakarta.validation.constraints.Min;
import org.springframework.boot.context.properties.ConfigurationProperties;
import org.springframework.stereotype.Component;
import org.springframework.validation.annotation.Validated;

/** Resource and request budgets apply in every profile, independently of game economics. */
@Component
@Validated
@ConfigurationProperties(prefix = "security")
public class SecurityProperties {
    @Min(1024) @Max(1048576) private int maxJsonBytes = 65536;
    @Min(1) @Max(64) private int maxZipEntries = 8;
    @Min(1024) @Max(16777216) private int maxZipEntryBytes = 16777216;
    @Min(1024) @Max(67108864) private int maxZipTotalBytes = 67108864;
    @Min(1) @Max(1024) private int maxStreamIdentities = 64;
    @Min(1000) @Max(3600000) private long streamLifetimeMs = 1800000;
    @Min(100) @Max(60000) private long streamHeartbeatMs = 15000;
    @Min(1) @Max(600) private int reconnectsPerMinute = 12;
    @Min(1) @Max(10000) private int maxTrackedClients = 512;
    @Min(1) @Max(1000) private int requestsPerSecond = 1000;
    @Min(1) @Max(1000) private int mutationsPerSecond = 100;
    @Min(1) @Max(25000) private int authenticationAttemptsPerIpPerSecond = 4000;
    @Min(1) @Max(1000) private int failedAuthenticationPerIpPerMinute = 30;
    @Min(1) @Max(100000) private int maxContractsPerTeam = 5000;
    @Min(1) @Max(10000) private int maxLiveContractsPerTeam = 256;
    @Min(1) @Max(10000) private int pricingHistoryPerVariant = 512;

    public int getMaxJsonBytes() { return maxJsonBytes; }
    public int getMaxZipEntries() { return maxZipEntries; }
    public void setMaxZipEntries(int value) { maxZipEntries = value; }
    public int getMaxZipEntryBytes() { return maxZipEntryBytes; }
    public void setMaxZipEntryBytes(int value) { maxZipEntryBytes = value; }
    public int getMaxZipTotalBytes() { return maxZipTotalBytes; }
    public void setMaxZipTotalBytes(int value) { maxZipTotalBytes = value; }
    public void setMaxJsonBytes(int value) { maxJsonBytes = value; }
    public int getMaxStreamIdentities() { return maxStreamIdentities; }
    public void setMaxStreamIdentities(int value) { maxStreamIdentities = value; }
    public long getStreamLifetimeMs() { return streamLifetimeMs; }
    public void setStreamLifetimeMs(long value) { streamLifetimeMs = value; }
    public long getStreamHeartbeatMs() { return streamHeartbeatMs; }
    public void setStreamHeartbeatMs(long value) { streamHeartbeatMs = value; }
    public int getReconnectsPerMinute() { return reconnectsPerMinute; }
    public void setReconnectsPerMinute(int value) { reconnectsPerMinute = value; }
    public int getMaxTrackedClients() { return maxTrackedClients; }
    public void setMaxTrackedClients(int value) { maxTrackedClients = value; }
    public int getRequestsPerSecond() { return requestsPerSecond; }
    public void setRequestsPerSecond(int value) { requestsPerSecond = value; }
    public int getMutationsPerSecond() { return mutationsPerSecond; }
    public void setMutationsPerSecond(int value) { mutationsPerSecond = value; }
    public int getAuthenticationAttemptsPerIpPerSecond() { return authenticationAttemptsPerIpPerSecond; }
    public void setAuthenticationAttemptsPerIpPerSecond(int value) { authenticationAttemptsPerIpPerSecond = value; }
    public int getFailedAuthenticationPerIpPerMinute() { return failedAuthenticationPerIpPerMinute; }
    public void setFailedAuthenticationPerIpPerMinute(int value) { failedAuthenticationPerIpPerMinute = value; }
    public int getMaxContractsPerTeam() { return maxContractsPerTeam; }
    public void setMaxContractsPerTeam(int value) { maxContractsPerTeam = value; }
    public int getMaxLiveContractsPerTeam() { return maxLiveContractsPerTeam; }
    public void setMaxLiveContractsPerTeam(int value) { maxLiveContractsPerTeam = value; }
    public int getPricingHistoryPerVariant() { return pricingHistoryPerVariant; }
    public void setPricingHistoryPerVariant(int value) { pricingHistoryPerVariant = value; }
}
