package com.hackathon.retail.dto;

import jakarta.validation.constraints.Max;
import jakarta.validation.constraints.Min;
import jakarta.validation.constraints.NotNull;
import jakarta.validation.constraints.Positive;
import tools.jackson.databind.annotation.JsonDeserialize;

public record ContractRequest(
        @NotNull(message = "supplierId is required")
        @Positive(message = "supplierId must be positive")
        @JsonDeserialize(using = StrictIdDeserializer.class)
        Long supplierId,

        @NotNull(message = "storeId is required")
        @Positive(message = "storeId must be positive")
        @JsonDeserialize(using = StrictIdDeserializer.class)
        Long storeId,

        // Upper bounds (vs. the chosen supplier's capacity, and vs. the game length) are
        // enforced in ContractService from live config, so there is a single source of truth.
        @Min(value = 1, message = "quantityPerTick must be at least 1")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        int quantityPerTick,

        @Min(value = 1, message = "offeredPrice must be at least 1")
        @Max(value = 1_000_000, message = "offeredPrice must not exceed 1000000")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        long offeredPrice,

        @Min(value = 1, message = "durationTicks must be at least 1")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        int durationTicks) {}
