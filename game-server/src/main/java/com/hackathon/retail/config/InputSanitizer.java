package com.hackathon.retail.config;

import java.util.regex.Pattern;

/**
 * Guards raw strings received from untrusted callers before they are used in
 * lookups or passed deeper into the application.
 *
 * Rules applied:
 *  - null / blank → rejected (returns null so callers can treat it uniformly)
 *  - length cap enforced before any regex work (avoids ReDoS on huge inputs)
 *  - non-printable / control characters stripped
 *  - for API keys: only alphanumeric + hyphen + underscore allowed (UUIDv4 style)
 *  - for enum-like identifiers: only uppercase letters + underscore allowed
 */
public final class InputSanitizer {

    // API keys are UUID-style: hex digits and hyphens, e.g. "550e8400-e29b-41d4-a716-446655440000"
    private static final Pattern API_KEY_PATTERN = Pattern.compile("[A-Za-z0-9\\-_]{1,64}");

    // Product categories and quality tiers are SCREAMING_SNAKE_CASE identifiers
    private static final Pattern ENUM_IDENTIFIER_PATTERN = Pattern.compile("[A-Z][A-Z0-9_]{0,19}");

    private static final int MAX_API_KEY_LENGTH = 64;
    private static final int MAX_IDENTIFIER_LENGTH = 20;

    private InputSanitizer() {}

    /**
     * Returns the sanitised API key, or null if the value is absent, too long,
     * or contains characters outside the allowed set.
     */
    public static String sanitizeApiKey(String raw) {
        if (raw == null || raw.isBlank()) return null;
        if (raw.length() > MAX_API_KEY_LENGTH) return null;
        String stripped = stripControlChars(raw);
        return API_KEY_PATTERN.matcher(stripped).matches() ? stripped : null;
    }

    /**
     * Returns the sanitised enum identifier (productCategory, qualityTier), or
     * null if the value is absent, too long, or contains unexpected characters.
     */
    public static String sanitizeEnumIdentifier(String raw) {
        if (raw == null || raw.isBlank()) return null;
        if (raw.length() > MAX_IDENTIFIER_LENGTH) return null;
        String stripped = stripControlChars(raw);
        return ENUM_IDENTIFIER_PATTERN.matcher(stripped).matches() ? stripped : null;
    }

    /** Removes ASCII control characters (0x00–0x1F and 0x7F). */
    private static String stripControlChars(String s) {
        return s.replaceAll("[\\x00-\\x1F\\x7F]", "");
    }
}
