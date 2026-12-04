package com.hackathon.retail.config;

import com.fasterxml.jackson.core.JsonParser;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.dataformat.yaml.YAMLFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.core.io.Resource;
import org.springframework.stereotype.Component;

import java.io.IOException;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

@Component
public class ProductCatalog {
    // Match the existing product_category and quality_tier VARCHAR(50) columns.
    private static final int MAX_NAME_LENGTH = 50;
    private final Map<String, Set<String>> qualitiesByCategory;

    public ProductCatalog(@Value("classpath:config/products.yaml") Resource resource) throws IOException {
        ObjectMapper yaml = new ObjectMapper(new YAMLFactory())
            .enable(JsonParser.Feature.STRICT_DUPLICATE_DETECTION);
        Definition definition;
        try (var input = resource.getInputStream()) {
            definition = yaml.readValue(input, Definition.class);
        }
        if (definition == null || definition.products() == null || definition.products().isEmpty()) {
            throw new IllegalStateException("products.yaml must define a nonempty product catalog");
        }
        Map<String, Set<String>> categories = new HashMap<>();
        for (var entry : definition.products().entrySet()) {
            String category = entry.getKey();
            List<String> qualities = entry.getValue();
            if (!validName(category) || qualities == null || qualities.isEmpty()
                || qualities.stream().anyMatch(quality -> !validName(quality))
                || new HashSet<>(qualities).size() != qualities.size()) {
                throw new IllegalStateException("Invalid product or quality definition in products.yaml: " + category
                    + "; names must be nonblank, at most " + MAX_NAME_LENGTH
                    + " characters and without surrounding whitespace; qualities must be nonempty and unique");
            }
            categories.put(category, Set.copyOf(qualities));
        }
        qualitiesByCategory = Map.copyOf(categories);
    }

    public boolean contains(String productCategory, String qualityTier) {
        if (productCategory == null || qualityTier == null) return false;
        Set<String> qualities = qualitiesByCategory.get(productCategory);
        return qualities != null && qualities.contains(qualityTier);
    }

    public long productVariantCount() {
        return qualitiesByCategory.values().stream().mapToLong(Set::size).sum();
    }

    private static boolean validName(String value) {
        return value != null && !value.isBlank() && value.length() <= MAX_NAME_LENGTH
            && value.equals(value.strip());
    }

    private record Definition(Map<String, List<String>> products) {}
}
