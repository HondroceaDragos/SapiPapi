package com.hackathon.retail.dto;

import java.util.List;

public record CompetitionClassificationResponse(
        String label,
        List<RoundInfo> rounds,
        List<TeamRow> standings
) {
    public record RoundInfo(long gameId, String gameName, String status) {}

    public record TeamRow(
            String teamName,
            List<RoundScore> roundScores,
            long overallScore,
            String classificationStatus
    ) {}

    public record RoundScore(
            Long score,
            boolean inProgress,
            String classificationStatus
    ) {}
}
