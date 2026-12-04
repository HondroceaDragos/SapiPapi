package com.hackathon.retail.config;

import jakarta.validation.ConstraintViolationException;
import com.hackathon.retail.service.GameRuleException;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.MethodArgumentNotValidException;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.bind.annotation.RestControllerAdvice;
import org.springframework.http.converter.HttpMessageNotReadableException;

import java.util.Map;
import java.util.NoSuchElementException;
import java.util.stream.Collectors;

@RestControllerAdvice
public class GlobalExceptionHandler {

    @ExceptionHandler(GameRuleException.class)
    public ResponseEntity<Map<String, String>> handleGameRule(GameRuleException e) {
        io.micrometer.core.instrument.Metrics.counter("game.action.rejections",
            "code", e.getCode(), "status", String.valueOf(e.getStatus().value())).increment();
        DiagnosticLog.sampled(org.slf4j.LoggerFactory.getLogger(GlobalExceptionHandler.class),
            "rule." + e.getCode(), "code={} status={}", e.getCode(), e.getStatus().value());
        var response = ResponseEntity.status(e.getStatus());
        if (e.getStatus().value() == 429) response.header("Retry-After", "1");
        if (e.getCode().equals("STREAM_RECONNECT_LIMIT")) response.header("X-Limit-Budget", "stream_reconnects");
        if (e.getCode().equals("STREAM_BUSY") || e.getCode().equals("STREAM_CAPACITY"))
            response.header("X-Limit-Budget", "stream_admission");
        return response.body(Map.of("code", e.getCode(), "error", e.getMessage()));
    }

    @ExceptionHandler(HttpMessageNotReadableException.class)
    public ResponseEntity<Map<String, String>> handleUnreadable(HttpMessageNotReadableException failure) {
        for (Throwable cause = failure; cause != null; cause = cause.getCause()) {
            if (cause instanceof JsonBodyLimitFilter.PayloadTooLarge)
                return ResponseEntity.status(413).body(Map.of("error", "JSON request body exceeds the configured size limit"));
            if (cause instanceof IllegalArgumentException invalid) return handleBadRequest(invalid);
        }
        return ResponseEntity.badRequest().body(Map.of("error", "Request body must contain valid JSON"));
    }

    @ExceptionHandler(MethodArgumentNotValidException.class)
    public ResponseEntity<Map<String, Object>> handleValidation(MethodArgumentNotValidException e) {
        var errors = e.getBindingResult().getFieldErrors().stream()
                .collect(Collectors.toMap(
                        f -> f.getField(),
                        f -> f.getDefaultMessage(),
                        (a, b) -> a));
        return ResponseEntity.badRequest().body(Map.of("errors", errors));
    }

    @ExceptionHandler(ConstraintViolationException.class)
    public ResponseEntity<Map<String, Object>> handleConstraintViolation(ConstraintViolationException e) {
        var errors = e.getConstraintViolations().stream()
                .collect(Collectors.toMap(
                        v -> v.getPropertyPath().toString(),
                        v -> v.getMessage(),
                        (a, b) -> a));
        return ResponseEntity.badRequest().body(Map.of("errors", errors));
    }

    @ExceptionHandler(IllegalArgumentException.class)
    public ResponseEntity<Map<String, String>> handleBadRequest(IllegalArgumentException e) {
        return ResponseEntity.badRequest().body(Map.of("error", e.getMessage()));
    }

    @ExceptionHandler(IllegalStateException.class)
    public ResponseEntity<Map<String, String>> handleConflict(IllegalStateException e) {
        return ResponseEntity.status(HttpStatus.CONFLICT).body(Map.of("error", e.getMessage()));
    }

    @ExceptionHandler(SecurityException.class)
    public ResponseEntity<Map<String, String>> handleForbidden(SecurityException e) {
        return ResponseEntity.status(HttpStatus.FORBIDDEN).body(Map.of("error", e.getMessage()));
    }

    @ExceptionHandler(NoSuchElementException.class)
    public ResponseEntity<Map<String, String>> handleNotFound(NoSuchElementException e) {
        return ResponseEntity.status(HttpStatus.NOT_FOUND).body(Map.of("error", e.getMessage()));
    }
}
