package com.hackathon.retail.service;

import org.springframework.http.HttpStatus;

/** A rejected game action with a stable, machine-readable reason. */
public final class GameRuleException extends IllegalStateException {
    private final HttpStatus status;
    private final String code;

    public GameRuleException(HttpStatus status, String code, String message) {
        super(message);
        this.status = status;
        this.code = code;
    }

    public HttpStatus getStatus() { return status; }
    public String getCode() { return code; }
    public static GameRuleException conflict(String code, String message) {
        return new GameRuleException(HttpStatus.CONFLICT, code, message);
    }
    public static GameRuleException invalid(String code, String message) {
        return new GameRuleException(HttpStatus.BAD_REQUEST, code, message);
    }
}
