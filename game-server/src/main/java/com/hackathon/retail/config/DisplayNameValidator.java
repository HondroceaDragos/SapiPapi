package com.hackathon.retail.config;

import java.text.Normalizer;
import java.util.Locale;

/** Unicode rules shared with map-renderer/teamNames.mjs. Identity remains the fixed team name. */
public final class DisplayNameValidator {
    private DisplayNameValidator() {}

    public static String validate(String raw) {
        if (raw == null || raw.codePoints().anyMatch(DisplayNameValidator::isForbidden)) {
            throw new IllegalArgumentException("Display names cannot contain control or text-direction characters");
        }
        String name = Normalizer.normalize(raw, Normalizer.Form.NFC);
        int start = 0, end = name.length();
        while (start < end && isSpace(name.codePointAt(start)))
            start += Character.charCount(name.codePointAt(start));
        while (end > start && isSpace(name.codePointBefore(end)))
            end -= Character.charCount(name.codePointBefore(end));
        name = name.substring(start, end);
        if (name.codePointCount(0, name.length()) > 40) {
            throw new IllegalArgumentException("Display names must contain at most 40 characters");
        }
        if (name.codePoints().noneMatch(DisplayNameValidator::isVisible)) {
            throw new IllegalArgumentException("Display names must contain at least one visible character");
        }
        return name;
    }

    /** Compare both new and legacy names without case, spacing or invisible-formatting disguises. */
    public static String comparisonKey(String name) {
        StringBuilder plain = new StringBuilder();
        name.codePoints().filter(cp -> !isComparisonIgnorable(cp)).forEach(plain::appendCodePoint);
        String folded = Normalizer.normalize(plain, Normalizer.Form.NFKC).toUpperCase(Locale.ROOT);
        folded = Normalizer.normalize(folded, Normalizer.Form.NFKC);
        StringBuilder key = new StringBuilder();
        boolean space = false;
        for (int cp : folded.codePoints().toArray()) {
            if (isSpace(cp) || isBlankFiller(cp)) {
                space = !key.isEmpty();
            } else {
                if (space) key.append(' ');
                key.appendCodePoint(cp);
                space = false;
            }
        }
        return key.toString();
    }

    private static boolean isComparisonIgnorable(int cp) {
        return Character.getType(cp) == Character.FORMAT || cp == 0x034F
            || cp >= 0x180B && cp <= 0x180D || cp == 0x180F
            || cp >= 0xFE00 && cp <= 0xFE0F || cp >= 0xE0100 && cp <= 0xE01EF;
    }

    private static boolean isSpace(int cp) {
        return Character.isWhitespace(cp) || Character.isSpaceChar(cp);
    }

    private static boolean isForbidden(int cp) {
        int type = Character.getType(cp);
        return Character.isISOControl(cp) || type == Character.SURROGATE
            || type == Character.LINE_SEPARATOR || type == Character.PARAGRAPH_SEPARATOR
            // Unicode Bidi_Control: marks, embeddings, overrides and isolates.
            || cp == 0x061C || cp == 0x200E || cp == 0x200F
            || cp >= 0x202A && cp <= 0x202E || cp >= 0x2066 && cp <= 0x2069;
    }

    private static boolean isVisible(int cp) {
        // These blank fillers have letter/symbol categories, despite having no visible glyph.
        if (isBlankFiller(cp)) return false;
        return switch (Character.getType(cp)) {
            case Character.UPPERCASE_LETTER, Character.LOWERCASE_LETTER, Character.TITLECASE_LETTER,
                 Character.MODIFIER_LETTER, Character.OTHER_LETTER, Character.DECIMAL_DIGIT_NUMBER,
                 Character.LETTER_NUMBER, Character.OTHER_NUMBER, Character.CONNECTOR_PUNCTUATION,
                 Character.DASH_PUNCTUATION, Character.START_PUNCTUATION, Character.END_PUNCTUATION,
                 Character.INITIAL_QUOTE_PUNCTUATION, Character.FINAL_QUOTE_PUNCTUATION,
                 Character.OTHER_PUNCTUATION, Character.MATH_SYMBOL, Character.CURRENCY_SYMBOL,
                 Character.MODIFIER_SYMBOL, Character.OTHER_SYMBOL -> true;
            default -> false; // Spaces, combining marks and formatting alone cannot form a name.
        };
    }

    private static boolean isBlankFiller(int cp) {
        return cp == 0x115F || cp == 0x1160 || cp == 0x2800 || cp == 0x3164 || cp == 0xFFA0;
    }
}
