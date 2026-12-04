package com.hackathon.retail.config;

import java.util.Set;

public final class CredentialPolicy {
    private CredentialPolicy() {}
    private static final Set<String> DEMO_KEYS = Set.of("spectator",
        "alpha-key-00000001", "beta-key-00000002", "gamma-key-00000003",
        "delta-key-00000004", "epsilon-key-00000005", "zeta-key-00000006",
        "eta-key-00000007", "theta-key-00000008",
        "beta-key-000000002", "epsilon-key-0000005", "eta-key-000000007");

    public static void requireAdminSecret(String secret) {
        if (secret == null || secret.length() < 32 || secret.length() > 256
                || secret.isBlank() || secret.equals("changeme-local")
                || secret.chars().anyMatch(Character::isWhitespace)
                || secret.chars().distinct().count() < 8) {
            throw new IllegalStateException("Set ADMIN_SECRET to a randomly generated secret of 32-256 characters");
        }
    }

    private static boolean isDemoKey(String key) {
        // Zero padding changes demo key length without adding randomness.
        return DEMO_KEYS.stream().anyMatch(demo -> key.startsWith(demo)
                && key.substring(demo.length()).chars().allMatch(c -> c == '0'));
    }

    public static void requireStoredTeamKey(String hash, boolean productionSafe) {
        if (!productionSafe || hash == null || !hash.matches("[0-9a-f]{64}"))
            throw new IllegalStateException("Production teams require validated credential hashes; rotate demo or weak credentials");
    }

    public static void requireTeamKey(String key) {
        if (key == null || key.length() < 32 || isDemoKey(key)
                || !key.equals(InputSanitizer.sanitizeApiKey(key))
                || key.chars().distinct().count() < 8) {
            throw new IllegalStateException("Production team keys must be random 32-64 character API keys; rotate demo credentials");
        }
    }
}
