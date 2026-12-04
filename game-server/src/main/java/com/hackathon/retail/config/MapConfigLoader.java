package com.hackathon.retail.config;

import com.fasterxml.jackson.core.JsonParser;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.dataformat.yaml.YAMLFactory;
import com.hackathon.retail.domain.*;
import com.hackathon.retail.repository.*;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.boot.ApplicationArguments;
import org.springframework.boot.ApplicationRunner;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.core.io.ClassPathResource;
import org.springframework.core.io.Resource;
import org.springframework.core.env.Environment;
import org.springframework.core.env.Profiles;
import org.springframework.stereotype.Component;
import org.springframework.transaction.annotation.Transactional;

import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.ArrayList;
import java.util.LinkedHashMap;

@Component
public class MapConfigLoader implements ApplicationRunner {
    private static final Logger log = LoggerFactory.getLogger(MapConfigLoader.class);

    private final StoreRepository storeRepo;
    private final ZoneRepository zoneRepo;
    private final SupplierRepository supplierRepo;
    private final GameMapRepository mapRepo;
    private final GameProperties gameProps;
    private final ProductCatalog productCatalog;
    private final Environment environment;
    private final Resource storesResource;
    private final Resource zonesResource;
    private final Resource suppliersResource;

    @Autowired
    public MapConfigLoader(StoreRepository storeRepo, ZoneRepository zoneRepo,
                           SupplierRepository supplierRepo, GameMapRepository mapRepo,
                           GameProperties gameProps, ProductCatalog productCatalog, Environment environment) {
        this(storeRepo, zoneRepo, supplierRepo, mapRepo, gameProps, productCatalog,
            new ClassPathResource("config/stores.yaml"), new ClassPathResource("config/zones.yaml"),
            new ClassPathResource("config/suppliers.yaml"), environment);
    }

    MapConfigLoader(StoreRepository storeRepo, ZoneRepository zoneRepo, SupplierRepository supplierRepo,
                    GameMapRepository mapRepo, GameProperties gameProps, ProductCatalog productCatalog,
                    Resource storesResource, Resource zonesResource, Resource suppliersResource, Environment environment) {
        this.storeRepo = storeRepo;
        this.zoneRepo = zoneRepo;
        this.supplierRepo = supplierRepo;
        this.mapRepo = mapRepo;
        this.gameProps = gameProps;
        this.productCatalog = productCatalog;
        this.environment = environment;
        this.storesResource = storesResource;
        this.zonesResource = zonesResource;
        this.suppliersResource = suppliersResource;
    }

    @Override
    @Transactional
    public void run(ApplicationArguments args) throws Exception {
        // Validate any already-persisted suppliers before seeding or skipping, so a poisoned
        // product/quality in the database is rejected on every startup, not just the first seed.
        List<Supplier> persistedSuppliers = supplierRepo.findAll();
        for (Supplier s : persistedSuppliers) {
            validateSupplierProduct(s.getName(), s.getProductCategory(), s.getQualityTier());
        }
        MapNumericValidator.validateSuppliers(persistedSuppliers, gameProps);
        List<Zone> persistedZones = zoneRepo.findAll();
        MapNumericValidator.validate(storeRepo.findAll(), persistedZones, persistedSuppliers,
            gameProps, productCatalog.productVariantCount());

        // Production maps are uploaded through the admin UI; bundled data is only a local/test fixture.
        if (!environment.acceptsProfiles(Profiles.of("local", "test"))) return;

        // Find-or-create the Default map locally. Runs on every local/test boot so that on first boot the
        // Default map exists before seeding, and on subsequent boots any null-map rows
        // (e.g. from before this feature was added) are tagged.
        GameMap defaultMap = mapRepo.findByName("Default").orElseGet(() -> {
            GameMap m = new GameMap();
            m.setName("Default");
            m.setDescription("Built-in map loaded from classpath configuration");
            m.setCreatedAt(Instant.now());
            return mapRepo.save(m);
        });

        if (storeRepo.count() > 0) {
            // Assign any zones/suppliers that predate the map feature to the Default map.
            persistedZones.stream()
                .filter(z -> z.getMap() == null)
                .forEach(z -> { z.setMap(defaultMap); zoneRepo.save(z); });
            supplierRepo.findAll().stream()
                .filter(s -> s.getMap() == null)
                .forEach(s -> { s.setMap(defaultMap); supplierRepo.save(s); });
            log.info("Stored map passed numeric validation; skipping seeding");
            return;
        }

        // Read and validate the complete map before making any writes.
        Map<String, Store> storesByName = new LinkedHashMap<>();
        for (JsonNode s : readEntries(storesResource, "stores")) {
            String name = name(s, "stores.yaml");
            Store store = new Store();
            store.setName(name);
            store.setShelfCapacity((int) integer(s, "shelfCapacity", 1, Integer.MAX_VALUE, "stores.yaml '" + name + "'"));
            store.setCurrentRating(gameProps.getInitialRating());
            if (storesByName.putIfAbsent(name, store) != null) {
                throw new IllegalStateException("stores.yaml: duplicate store '" + name + "'");
            }
        }

        List<Zone> zones = new ArrayList<>();
        for (JsonNode z : readEntries(zonesResource, "zones")) {
            String name = name(z, "zones.yaml");
            Zone zone = new Zone();
            zone.setName(name);
            zone.setPopulation((int) integer(z, "population", 0, Integer.MAX_VALUE, "zones.yaml '" + name + "'"));
            zone.setMap(defaultMap);
            JsonNode members = z.path("stores");
            if (!members.isArray()) throw new IllegalStateException("zones.yaml '" + name + "': stores must be a list");
            List<Store> stores = new ArrayList<>();
            for (JsonNode member : members) {
                Store store = member.isTextual() ? storesByName.get(member.textValue()) : null;
                if (store == null) throw new IllegalStateException("zones.yaml '" + name + "': unknown store " + member);
                stores.add(store);
            }
            zone.setStores(stores);
            zones.add(zone);
        }

        List<Supplier> suppliers = new ArrayList<>();
        for (JsonNode s : readEntries(suppliersResource, "suppliers")) {
            String name = name(s, "suppliers.yaml");
            String category = s.path("productCategory").asText(null);
            String quality = s.path("qualityTier").asText(null);
            validateSupplierProduct(name, category, quality);
            Supplier supplier = new Supplier();
            supplier.setName(name);
            supplier.setProductCategory(category);
            supplier.setQualityTier(quality);
            supplier.setPricePerUnit(integer(s, "pricePerUnit", 1, Long.MAX_VALUE, "suppliers.yaml '" + name + "'"));
            supplier.setCapacityPerTick((int) integer(s, "capacityPerTick", 1, Integer.MAX_VALUE, "suppliers.yaml '" + name + "'"));
            supplier.setUsedCapacity(0);
            supplier.setMap(defaultMap);
            suppliers.add(supplier);
        }
        List<Store> stores = List.copyOf(storesByName.values());
        MapNumericValidator.validate(stores, zones, suppliers, gameProps, productCatalog.productVariantCount());
        storeRepo.saveAll(stores);
        zoneRepo.saveAll(zones);
        supplierRepo.saveAll(suppliers);
        log.info("Static config loaded: {} stores, {} zones, {} suppliers (map: Default)",
            storeRepo.count(), zoneRepo.count(), supplierRepo.count());
    }

    private JsonNode readEntries(Resource resource, String field) throws Exception {
        ObjectMapper yaml = new ObjectMapper(new YAMLFactory())
            .enable(JsonParser.Feature.STRICT_DUPLICATE_DETECTION);
        try (var input = resource.getInputStream()) {
            JsonNode root = yaml.readTree(input);
            if (root == null || !root.path(field).isArray()) {
                throw new IllegalStateException(field + ".yaml: '" + field + "' must be a list");
            }
            return root.path(field);
        }
    }

    private String name(JsonNode node, String file) {
        JsonNode name = node.path("name");
        if (!name.isTextual() || name.textValue().isBlank()) {
            throw new IllegalStateException(file + ": every entry must have a nonblank name");
        }
        return name.textValue();
    }

    private long integer(JsonNode node, String field, long min, long max, String location) {
        JsonNode value = node.path(field);
        if (!value.isIntegralNumber() || !value.canConvertToLong()
                || value.longValue() < min || value.longValue() > max) {
            throw new IllegalStateException(location + ": " + field + " must be an integer between "
                + min + " and " + max + " (received " + value + ")");
        }
        return value.longValue();
    }

    private void validateSupplierProduct(String name, String category, String quality) {
        if (!productCatalog.contains(category, quality)) {
            throw new IllegalStateException("Supplier '" + name
                + "' references a product or quality not defined in products.yaml: " + category + "/" + quality);
        }
    }
}
