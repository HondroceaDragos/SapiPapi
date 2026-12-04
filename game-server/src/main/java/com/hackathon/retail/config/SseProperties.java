package com.hackathon.retail.config;

import jakarta.validation.constraints.Max;
import jakarta.validation.constraints.Min;
import org.springframework.boot.context.properties.ConfigurationProperties;
import org.springframework.stereotype.Component;
import org.springframework.validation.annotation.Validated;

@Component
@Validated
@ConfigurationProperties(prefix = "sse")
public class SseProperties {
    @Min(1) private int sseQueueCapacity = 32;
    @Min(1) @Max(Long.MAX_VALUE / 1_000_000) private long sseSendTimeoutMs = 2000;

    public int getSseQueueCapacity() { return sseQueueCapacity; }
    public void setSseQueueCapacity(int value) { sseQueueCapacity = value; }
    public long getSseSendTimeoutMs() { return sseSendTimeoutMs; }
    public void setSseSendTimeoutMs(long value) { sseSendTimeoutMs = value; }
}
