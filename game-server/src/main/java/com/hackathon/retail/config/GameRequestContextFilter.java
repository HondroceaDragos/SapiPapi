package com.hackathon.retail.config;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.springframework.web.filter.OncePerRequestFilter;
import java.io.IOException;
import java.util.UUID;
import java.util.concurrent.TimeUnit;
import com.hackathon.retail.service.GameStateService;
import io.micrometer.core.instrument.Metrics;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.slf4j.MDC;
import org.springframework.web.servlet.HandlerMapping;

/** Capture the game before authentication/body parsing can delay a request across reset. */
public final class GameRequestContextFilter extends OncePerRequestFilter {
    private static final Logger log = LoggerFactory.getLogger(GameRequestContextFilter.class);
    private final GameLifecycle lifecycle;
    private final GameStateService game;
    public GameRequestContextFilter(GameLifecycle lifecycle) { this(lifecycle, null); }
    public GameRequestContextFilter(GameLifecycle lifecycle, GameStateService game) { this.lifecycle = lifecycle; this.game = game; }

    @Override protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response,
            FilterChain chain) throws ServletException, IOException {
        long started = System.nanoTime();
        String phase = game == null ? "unknown" : game.getPhase().name();
        boolean failed = false;
        try (var ignored = DiagnosticContext.open()) {
            MDC.remove("team");
            MDC.put("request", UUID.randomUUID().toString());
            Long gameId = game == null ? null : game.getActiveGameId();
            MDC.put("game", gameId == null ? "none" : String.valueOf(gameId));
            MDC.put("tick", game == null ? "unknown" : String.valueOf(game.getCurrentTick()));
            response.setHeader("X-Request-Id", MDC.get("request"));
            request.setAttribute(GameLifecycle.REQUEST_GENERATION, lifecycle.generation());
            try { chain.doFilter(request, response); }
            catch (IOException | ServletException | RuntimeException error) { failed = true; throw error; }
            finally {
                long elapsed = System.nanoTime() - started;
                int status = failed ? 500 : response.getStatus();
                String method = request.getMethod().matches("GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS") ? request.getMethod() : "OTHER";
                // Never log URLs, query strings, request bodies, or credential headers.
                Object matched = request.getAttribute(HandlerMapping.BEST_MATCHING_PATTERN_ATTRIBUTE);
                String route = matched == null ? fallbackRoute(request.getRequestURI()) : matched.toString();
                Object team = request.getAttribute(DiagnosticContext.TEAM);
                if (team != null) MDC.put("team", team.toString());
                Metrics.timer("game.request.duration", "method", method, "route", route, "status", Integer.toString(status))
                    .record(elapsed, TimeUnit.NANOSECONDS);
                String phaseEnd = game == null ? "unknown" : game.getPhase().name();
                if (status >= 400 || elapsed >= 500_000_000L)
                    DiagnosticLog.sampled(log, status >= 400 ? "request." + status : "request.slow",
                        "method={} route={} status={} elapsedMs={} phaseStart={} phaseEnd={} streamOpen={}",
                        method, route, status, elapsed / 1_000_000, phase, phaseEnd, request.isAsyncStarted());
                else log.debug("request method={} route={} status={} elapsedMs={} phase={} streamOpen={}",
                    method, route, status, elapsed / 1_000_000, phaseEnd, request.isAsyncStarted());
            }
        }
    }
    private static String fallbackRoute(String path) {
        if (path.matches("/(game/state|teams/me|suppliers|leaderboard|stream|contracts|auction/bid|health|admin/supplier-links)")) return path;
        if (path.matches("/stores/[0-9]+/pricing")) return "/stores/{id}/pricing";
        if (path.matches("/(stores|contracts)/[0-9]+")) return path.startsWith("/stores/") ? "/stores/{id}" : "/contracts/{id}";
        return "unmapped";
    }
}
