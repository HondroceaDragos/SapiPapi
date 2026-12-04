package com.hackathon.retail.config;

import com.hackathon.retail.domain.Team;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.springframework.web.filter.OncePerRequestFilter;
import java.io.IOException;

public final class AuthenticatedRequestLimitFilter extends OncePerRequestFilter {
    private final RequestRateLimiter limiter;
    private final SecurityProperties properties;
    public AuthenticatedRequestLimitFilter(RequestRateLimiter limiter, SecurityProperties properties) {
        this.limiter = limiter; this.properties = properties;
    }
    @Override protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response,
            FilterChain chain) throws ServletException, IOException {
        String identity = request.getAttribute(ApiKeyFilter.AUTHENTICATED_TEAM) instanceof Team team
            ? "team:" + team.getId()
            : Boolean.TRUE.equals(request.getAttribute(ApiKeyFilter.AUTHENTICATED_ADMIN)) ? "admin" : null;
        if (identity != null) {
            int rate = properties.getRequestsPerSecond();
            if (!limiter.allow(identity, rate, 1000, rate * 2)) { reject(response, "requests"); return; }
            String method = request.getMethod();
            if (!method.equals("GET") && !method.equals("HEAD") && !method.equals("OPTIONS")) {
                int mutations = properties.getMutationsPerSecond();
                if (!limiter.allow("mutation:" + identity, mutations, 1000, mutations * 2)) { reject(response, "mutations"); return; }
            }
        }
        chain.doFilter(request, response);
    }
    public static void reject(HttpServletResponse response) throws IOException {
        reject(response, "unknown");
    }
    public static void reject(HttpServletResponse response, String budget) throws IOException {
        response.setHeader("X-Limit-Budget", budget);
        response.setHeader("Retry-After", "1");
        JsonResponses.error(response, 429, "REQUEST_LIMIT", "Too many requests; retry shortly");
    }
}
