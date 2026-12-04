package com.hackathon.retail.dto;

import jakarta.validation.constraints.Max;
import jakarta.validation.constraints.Min;
import jakarta.validation.constraints.NotBlank;
import jakarta.validation.constraints.Pattern;
import jakarta.validation.constraints.Size;
import tools.jackson.databind.annotation.JsonDeserialize;

public record PricingRequest(
        @NotBlank(message = "productCategory is required")
        @Size(min = 2, max = 20, message = "productCategory must be between 2 and 20 characters")
        @Pattern(regexp = "[A-Z][A-Z0-9_]{1,19}", message = "productCategory must be an uppercase identifier (e.g. PRODUCE)")
        String productCategory,

        @NotBlank(message = "qualityTier is required")
        @Size(min = 2, max = 20, message = "qualityTier must be between 2 and 20 characters")
        @Pattern(regexp = "[A-Z][A-Z0-9_]{1,19}", message = "qualityTier must be an uppercase identifier (e.g. STANDARD)")
        String qualityTier,

        @Min(value = 1, message = "price must be at least 1")
        @Max(value = 1_000_000, message = "price must not exceed 1000000")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        long price) {}
