package com.hackathon.retail.config;

import com.hackathon.retail.domain.Team;
import com.hackathon.retail.repository.TeamRepository;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.springframework.security.authentication.UsernamePasswordAuthenticationToken;
import org.springframework.security.core.context.SecurityContextHolder;
import org.springframework.security.web.context.RequestAttributeSecurityContextRepository;
import org.springframework.web.filter.OncePerRequestFilter;
import java.io.IOException;
import java.util.List;

public class ApiKeyFilter extends OncePerRequestFilter {
    public static final String AUTHENTICATED_TEAM = ApiKeyFilter.class.getName() + ".team";
    public static final String AUTHENTICATED_ADMIN = ApiKeyFilter.class.getName() + ".admin";
    private final TeamRepository teamRepository;
    private final String adminSecret;
    private final RequestRateLimiter limiter;
    private final SecurityProperties properties;
    private final boolean allowDemoKeys;
    private final RequestAttributeSecurityContextRepository securityContextRepository =
        new RequestAttributeSecurityContextRepository();

    public ApiKeyFilter(TeamRepository teamRepository, String adminSecret) {
        this(teamRepository, adminSecret, null, new SecurityProperties(), true);
    }

    public ApiKeyFilter(TeamRepository teamRepository, String adminSecret, RequestRateLimiter limiter,
            SecurityProperties properties, boolean allowDemoKeys) {
        this.teamRepository = teamRepository;
        this.adminSecret = adminSecret;
        this.limiter = limiter; this.properties = properties; this.allowDemoKeys = allowDemoKeys;
    }

    @Override
    protected boolean shouldNotFilter(HttpServletRequest request) {
        String path = request.getRequestURI();
        // Admin routes are protected by AdminSecretFilter.
        // player/map-renderer are public static UIs.
        return path.equals("/health") || path.equals("/metrics") || path.startsWith("/metrics/")
            || path.startsWith("/admin/") && !path.equals("/admin/supplier-links")
            || path.startsWith("/player/") || path.startsWith("/map-renderer/");
    }

    @Override
    protected void doFilterInternal(HttpServletRequest request,
                                    HttpServletResponse response,
                                    FilterChain chain) throws ServletException, IOException {
        if (request.getParameter("apiKey") != null) {
            JsonResponses.error(response, 400, null, "Send API keys in the X-Api-Key header, never in a URL");
            return;
        }
        String path = request.getRequestURI();
        boolean adminRead = "GET".equals(request.getMethod())
            && (path.equals("/game/state") || path.equals("/game/map") || path.equals("/suppliers") || path.matches("/stores/[0-9]+")
                || path.equals("/stream") || path.equals("/admin/supplier-links"))
            && adminSecret != null && !adminSecret.isBlank()
            && adminSecret.equals(request.getHeader("X-Admin-Secret"));
        int authRate = properties.getAuthenticationAttemptsPerIpPerSecond();
        String client = request.getRemoteAddr();
        // Verified administrators retain their separate request budget on permitted reads/streams.
        if (!adminRead && limiter != null && !limiter.allow("auth:" + client, authRate, 1000, authRate * 2)) {
            AuthenticatedRequestLimitFilter.reject(response, "authentication"); return;
        }
        String rawKey = request.getHeader("X-Api-Key");
        String key = InputSanitizer.sanitizeApiKey(rawKey);
        // An admin read uses the admin identity even if a team header was also supplied.
        Team team = adminRead || key == null ? null : teamRepository.findByApiKey(key).orElse(null);
        if (team != null && !allowDemoKeys) {
            try { CredentialPolicy.requireStoredTeamKey(team.getApiKeyHash(), team.isApiKeyProductionSafe()); }
            catch (IllegalStateException weakCredential) { team = null; }
        }
        // The administrator stream identity can never be authenticated as a team.
        if (team != null && com.hackathon.retail.api.SseController.ADMIN_STREAM.equals(team.getName())) team = null;
        if (team == null && !adminRead) {
            int failures = properties.getFailedAuthenticationPerIpPerMinute();
            if (limiter != null && !limiter.allow("failed:" + client, failures, 60000, failures)) {
                AuthenticatedRequestLimitFilter.reject(response, "failed_authentication"); return;
            }
            response.setStatus(HttpServletResponse.SC_UNAUTHORIZED);
            DiagnosticLog.rejection("authentication", "invalid_credentials", client, failures, 60000);
            response.setContentType("application/json");
            response.getWriter().write("{\"error\":\"Invalid or missing API key\"}");
            return;
        }
        var context = SecurityContextHolder.createEmptyContext();
        if (team != null) request.setAttribute(AUTHENTICATED_TEAM, team);
        if (adminRead) request.setAttribute(AUTHENTICATED_ADMIN, true);
        context.setAuthentication(UsernamePasswordAuthenticationToken.authenticated(
            team != null ? team.getName() : "Admin", null, List.of()));
        SecurityContextHolder.setContext(context);
        // Keep authentication available for later dispatches of this request, including SSE.
        securityContextRepository.saveContext(context, request, response);
        try (var ignored = DiagnosticContext.open()) {
            DiagnosticContext.team(request, team != null ? team.getName() : "admin");
            chain.doFilter(request, response);
        }
    }
}
