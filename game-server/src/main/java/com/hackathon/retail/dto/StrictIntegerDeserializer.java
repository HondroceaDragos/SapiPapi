package com.hackathon.retail.dto;

import tools.jackson.core.JsonParser;
import tools.jackson.core.JsonToken;
import tools.jackson.databind.BeanProperty;
import tools.jackson.databind.DeserializationContext;
import tools.jackson.databind.ValueDeserializer;

/** Accepts only integer JSON tokens for annotated int/long request fields. */
public final class StrictIntegerDeserializer extends ValueDeserializer<Number> {
    private final String fieldName;
    private final boolean readInt;

    public StrictIntegerDeserializer() {
        this("value", false);
    }

    private StrictIntegerDeserializer(String fieldName, boolean readInt) {
        this.fieldName = fieldName;
        this.readInt = readInt;
    }

    @Override
    public ValueDeserializer<?> createContextual(DeserializationContext context, BeanProperty property) {
        if (property == null) return this;
        Class<?> type = property.getType().getRawClass();
        return new StrictIntegerDeserializer(property.getName(), type == int.class || type == Integer.class);
    }

    @Override
    public Number deserialize(JsonParser parser, DeserializationContext context) {
        if (!parser.hasToken(JsonToken.VALUE_NUMBER_INT)) {
            // The existing IllegalArgumentException handler also handles deserialization causes.
            throw invalidInteger();
        }
        if (readInt) return parser.getIntValue();
        return parser.getLongValue();
    }

    @Override
    public Number getNullValue(DeserializationContext context) {
        throw invalidInteger();
    }

    private IllegalArgumentException invalidInteger() {
        return new IllegalArgumentException(fieldName + " must be an integer JSON number");
    }
}
