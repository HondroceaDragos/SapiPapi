package com.hackathon.retail.config;

import com.hackathon.retail.domain.Team;
import com.hackathon.retail.repository.TeamRepository;
import jakarta.servlet.http.HttpServletRequest;

/** Controllers also use this in local/standalone tests, where the authentication filter is absent. */
public final class RequestTeam {
    private RequestTeam() {}
    public static Team resolve(HttpServletRequest request, TeamRepository teams) {
        if (request.getAttribute(ApiKeyFilter.AUTHENTICATED_TEAM) instanceof Team team) {
            DiagnosticContext.team(request, team.getName());
            return team;
        }
        return resolveFresh(request, teams);
    }

    /** Recheck credentials under the mutation lock before updating readiness or registering a stream. */
    public static Team resolveFresh(HttpServletRequest request, TeamRepository teams) {
        if (request.getParameter("apiKey") != null) throw new SecurityException("Send API keys in the X-Api-Key header");
        String key = InputSanitizer.sanitizeApiKey(request.getHeader("X-Api-Key"));
        if (key == null) throw new SecurityException("A valid team API key is required");
        Team team = teams.findByApiKey(key).orElseThrow(() -> new SecurityException("Invalid team API key"));
        DiagnosticContext.team(request, team.getName());
        return team;
    }
}
