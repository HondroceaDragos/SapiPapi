package com.hackathon.retail.dto;

import jakarta.validation.constraints.Max;
import jakarta.validation.constraints.Min;
import jakarta.validation.constraints.NotNull;
import tools.jackson.databind.annotation.JsonDeserialize;

public record TeamBulkCreateRequest(
        @NotNull @Min(1) @Max(1000)
        @JsonDeserialize(using = StrictIntegerDeserializer.class) Integer count) {}
