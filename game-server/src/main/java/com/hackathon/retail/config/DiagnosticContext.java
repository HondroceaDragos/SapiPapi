package com.hackathon.retail.config;

import jakarta.servlet.http.HttpServletRequest;
import org.slf4j.MDC;
import java.util.Map;

/** Scoped context for request threads, transaction callbacks, and SSE writers. */
public final class DiagnosticContext implements AutoCloseable {
    public static final String TEAM = DiagnosticContext.class.getName() + ".team";
    private final Map<String, String> previous = MDC.getCopyOfContextMap();
    private DiagnosticContext() {}
    public static DiagnosticContext open() { return new DiagnosticContext(); }
    public static void team(HttpServletRequest request, String name) {
        String label = DiagnosticLog.safe(name);
        request.setAttribute(TEAM, label);
        MDC.put("team", label);
    }
    public static Runnable capture(Runnable action) {
        Map<String, String> captured = MDC.getCopyOfContextMap();
        return () -> {
            try (var ignored = open()) {
                restore(captured);
                action.run();
            }
        };
    }
    private static void restore(Map<String, String> context) {
        if (context == null) MDC.clear(); else MDC.setContextMap(context);
    }
    @Override public void close() { restore(previous); }
}
