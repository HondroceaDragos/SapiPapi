package com.hackathon.retail.config;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HexFormat;
import java.util.Objects;

/** High-entropy API keys use a deterministic SHA-256 digest for indexed authentication. */
public final class ApiKeyHasher {
    private ApiKeyHasher() {}

    public static String hash(String key) {
        Objects.requireNonNull(key, "API key is required");
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256")
                    .digest(key.getBytes(StandardCharsets.UTF_8)));
        } catch (NoSuchAlgorithmException unavailable) {
            throw new IllegalStateException("SHA-256 is unavailable", unavailable);
        }
    }
}
