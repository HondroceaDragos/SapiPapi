package com.hackathon.retail.dto;

import java.time.Instant;

public record MapSummaryResponse(
        long id,
        String name,
        String description,
        int zoneCount,
        int storeCount,
        int supplierCount,
        Instant createdAt
) {}
