package com.hackathon.retail.dto;

import jakarta.validation.constraints.Min;
import jakarta.validation.constraints.NotNull;
import jakarta.validation.constraints.Positive;
import tools.jackson.databind.annotation.JsonDeserialize;

public record BidRequest(
        @NotNull(message = "roundId is required")
        @Positive(message = "roundId must be positive")
        @JsonDeserialize(using = StrictIdDeserializer.class)
        Long roundId,

        @Min(value = 1, message = "bid amount must be at least 1")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        long amount) {}
