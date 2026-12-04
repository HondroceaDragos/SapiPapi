package com.hackathon.retail.dto;

import java.util.List;

public record TeamBulkDeleteResponse(int deletedCount, List<SkippedTeam> skipped) {
    public record SkippedTeam(long id, String name, String reason) {}
}
