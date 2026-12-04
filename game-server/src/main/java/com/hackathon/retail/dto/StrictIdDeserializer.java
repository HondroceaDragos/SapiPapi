package com.hackathon.retail.dto;

import tools.jackson.core.JsonParser;
import tools.jackson.core.JsonToken;
import tools.jackson.databind.DeserializationContext;
import tools.jackson.databind.ValueDeserializer;

/** Nullable IDs remain nullable; required IDs are enforced by Bean Validation. */
public final class StrictIdDeserializer extends ValueDeserializer<Long> {
    @Override public Long deserialize(JsonParser parser, DeserializationContext context) {
        if (!parser.hasToken(JsonToken.VALUE_NUMBER_INT))
            throw new IllegalArgumentException("Entity IDs must be integer JSON numbers");
        return parser.getLongValue();
    }
}
