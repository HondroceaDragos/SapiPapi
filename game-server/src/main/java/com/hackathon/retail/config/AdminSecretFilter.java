package com.hackathon.retail.config;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.springframework.web.filter.OncePerRequestFilter;
import org.springframework.security.authentication.UsernamePasswordAuthenticationToken;
import org.springframework.security.core.authority.SimpleGrantedAuthority;
import org.springframework.security.core.context.SecurityContextHolder;

import java.io.IOException;
import java.util.List;

public class AdminSecretFilter extends OncePerRequestFilter {

    private final String adminSecret;
    private final RequestRateLimiter limiter;
    private final SecurityProperties properties;

    public AdminSecretFilter(String adminSecret) {
        this(adminSecret, null, new SecurityProperties());
    }

    public AdminSecretFilter(String adminSecret, RequestRateLimiter limiter, SecurityProperties properties) {
        this.adminSecret = adminSecret;
        this.limiter = limiter;
        this.properties = properties;
    }

    @Override
    protected boolean shouldNotFilter(HttpServletRequest request) {
        String path = request.getRequestURI();
        if (path.equals("/metrics") || path.startsWith("/metrics/")) return false;
        // Static assets serve without a secret. Only admin API calls need it.
        // /admin/supplier-links handles its own auth (spectator/admin) in the controller.
        // Static assets under /admin/ are served without a secret.
        // API endpoints (/admin/game*, /admin/map*, /admin/status, /admin/games) require it.
        return !path.startsWith("/admin/")
            || path.endsWith(".html")
            || path.endsWith(".js")
            || path.endsWith(".css")
            || path.equals("/admin/supplier-links");
    }

    @Override
    protected void doFilterInternal(HttpServletRequest request,
                                    HttpServletResponse response,
                                    FilterChain chain) throws ServletException, IOException {
        String client = request.getRemoteAddr();
        String secret = request.getHeader("X-Admin-Secret");
        boolean validHeader = adminSecret != null && !adminSecret.isBlank() && adminSecret.equals(secret);
        int attempts = properties.getAuthenticationAttemptsPerIpPerSecond();
        // Only the verified admin secret bypasses the shared bot/IP authentication budget.
        // Invalid credentials still consume that budget.
        if (!validHeader && limiter != null && !limiter.allow("auth:" + client, attempts, 1000, attempts * 2)) {
            AuthenticatedRequestLimitFilter.reject(response, "authentication"); return;
        }
        if (!validHeader) {
            int failures = properties.getFailedAuthenticationPerIpPerMinute();
            if (limiter != null && !limiter.allow("failed:" + client, failures, 60000, failures)) {
                AuthenticatedRequestLimitFilter.reject(response, "failed_authentication"); return;
            }
            response.setStatus(HttpServletResponse.SC_UNAUTHORIZED);
            DiagnosticLog.rejection("authentication", "invalid_admin_credentials", client, failures, 60000);
            response.setContentType("application/json");
            response.getWriter().write("{\"error\":\"Invalid or missing admin secret\"}");
            return;
        }
        request.setAttribute(ApiKeyFilter.AUTHENTICATED_ADMIN, true);
        var context = SecurityContextHolder.createEmptyContext();
        context.setAuthentication(UsernamePasswordAuthenticationToken.authenticated("Admin", null,
            List.of(new SimpleGrantedAuthority("ROLE_ADMIN"))));
        SecurityContextHolder.setContext(context);
        try (var ignored = DiagnosticContext.open()) {
            DiagnosticContext.team(request, "admin");
            chain.doFilter(request, response);
        }
    }
}
