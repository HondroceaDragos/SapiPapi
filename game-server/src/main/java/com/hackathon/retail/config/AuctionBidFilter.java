package com.hackathon.retail.config;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.hackathon.retail.domain.GamePhase;
import com.hackathon.retail.domain.Team;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.GameStateService;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.springframework.web.filter.OncePerRequestFilter;
import org.springframework.web.util.UrlPathHelper;
import java.io.IOException;
import java.util.Map;

/** Runs before MVC deserializes the body, so malformed and rejected bids consume admission too. */
public final class AuctionBidFilter extends OncePerRequestFilter {
    private final TeamRepository teams;
    private final GameStateService game;
    private final GameLifecycle lifecycle;
    private final AuctionBidLimiter limiter;
    private final ObjectMapper mapper = new ObjectMapper();

    public AuctionBidFilter(TeamRepository teams, GameStateService game,
            GameLifecycle lifecycle, AuctionBidLimiter limiter) {
        this.teams = teams;
        this.game = game;
        this.lifecycle = lifecycle;
        this.limiter = limiter;
    }

    @Override protected boolean shouldNotFilter(HttpServletRequest request) {
        return !"POST".equals(request.getMethod())
            || !"/auction/bid".equals(UrlPathHelper.defaultInstance.getPathWithinApplication(request));
    }

    @Override protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response,
            FilterChain chain) throws ServletException, IOException {
        Team team = (Team) request.getAttribute(ApiKeyFilter.AUTHENTICATED_TEAM);
        if (team == null) {
            String key = request.getHeader("X-Api-Key");
            key = InputSanitizer.sanitizeApiKey(key);
            team = key == null ? null : teams.findByApiKey(key).orElse(null);
        }
        if (team == null) {
            reject(response, 401, "INVALID_API_KEY", "Invalid or missing API key");
            return;
        }
        request.setAttribute(ApiKeyFilter.AUTHENTICATED_TEAM, team);
        DiagnosticContext.team(request, team.getName());
        Object expected = request.getAttribute(GameLifecycle.REQUEST_GENERATION);
        if (expected instanceof Long value && value != lifecycle.generation()) {
            reject(response, 409, "GAME_RESET", "The game was reset; refresh game state");
            return;
        }
        if (game.getPhase() != GamePhase.AUCTION) {
            reject(response, 409, "WRONG_PHASE", "Bidding is only available during AUCTION");
            return;
        }
        if ("Spectator".equals(team.getName()) || !game.isParticipant(team.getId())) {
            reject(response, 403, "NOT_PARTICIPANT", "Team is not an auction participant");
            return;
        }
        long waitMs = limiter.retryAfterMs(team.getId());
        if (waitMs > 0) {
            DiagnosticLog.rejection("auction_bid", "cooldown", "team:" + team.getId(), 1, waitMs);
            response.setHeader("X-Limit-Budget", "auction_bid");
            response.setHeader("Retry-After", Long.toString(Math.max(1, Math.ceilDiv(waitMs, 1000L))));
            write(response, 429, Map.of("code", "BID_RATE_LIMITED", "error", "Wait before bidding again",
                "retryAfterMs", waitMs));
            return;
        }
        chain.doFilter(request, response);
    }

    private void reject(HttpServletResponse response, int status, String code, String message) throws IOException {
        write(response, status, Map.of("code", code, "error", message));
    }

    private void write(HttpServletResponse response, int status, Map<String, ?> body) throws IOException {
        response.setStatus(status);
        response.setContentType("application/json");
        response.setCharacterEncoding("UTF-8");
        mapper.writeValue(response.getWriter(), body);
    }
}
