package com.hackathon.retail.dto;

import jakarta.validation.constraints.NotBlank;

public record TeamCreateRequest(@NotBlank String name) {}
