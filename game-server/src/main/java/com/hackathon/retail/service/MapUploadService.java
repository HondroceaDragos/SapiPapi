package com.hackathon.retail.service;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.fasterxml.jackson.dataformat.yaml.YAMLFactory;
import com.hackathon.retail.config.GameProperties;
import com.hackathon.retail.config.MapNumericValidator;
import com.hackathon.retail.config.ProductCatalog;
import com.hackathon.retail.domain.*;
import com.hackathon.retail.dto.MapSummaryResponse;
import com.hackathon.retail.repository.*;
import org.springframework.cache.annotation.Cacheable;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.web.multipart.MultipartFile;

import java.io.IOException;
import java.io.InputStream;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.math.BigInteger;
import java.time.Instant;
import java.util.*;
import java.util.regex.Pattern;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;
import java.util.zip.ZipOutputStream;

@Service
public class MapUploadService {
    @org.springframework.beans.factory.annotation.Autowired
    private com.hackathon.retail.config.SecurityProperties security = new com.hackathon.retail.config.SecurityProperties();
    private static final Set<String> ZIP_FILES = Set.of("map.yaml", "stores.yaml", "zones.yaml", "suppliers.yaml",
            "generation.json", "outline.json", "stores-geo.json", "zones-geo.json");

    private final GameMapRepository mapRepo;
    private final StoreRepository storeRepo;
    private final ZoneRepository zoneRepo;
    private final SupplierRepository supplierRepo;
    private final ProductCatalog productCatalog;
    private final GameProperties gameProps;

    public MapUploadService(GameMapRepository mapRepo,
                            StoreRepository storeRepo,
                            ZoneRepository zoneRepo,
                            SupplierRepository supplierRepo,
                            ProductCatalog productCatalog,
                            GameProperties gameProps) {
        this.mapRepo = mapRepo;
        this.storeRepo = storeRepo;
        this.zoneRepo = zoneRepo;
        this.supplierRepo = supplierRepo;
        this.productCatalog = productCatalog;
        this.gameProps = gameProps;
    }

    @Transactional
    public GameMap uploadMap(MultipartFile file) throws IOException {
        ObjectMapper yaml = new ObjectMapper(new YAMLFactory());

        Map<String, byte[]> entries = readZip(file.getInputStream());
        byte[] mapYaml = requireEntry(entries, "map.yaml");
        byte[] storesYaml = requireEntry(entries, "stores.yaml");
        byte[] zonesYaml = requireEntry(entries, "zones.yaml");
        byte[] suppliersYaml = requireEntry(entries, "suppliers.yaml");

        @SuppressWarnings("unchecked")
        Map<String, Object> mapDef = yaml.readValue(mapYaml, Map.class);
        String name = (String) mapDef.get("name");
        String description = (String) mapDef.get("description");
        if (name == null || name.isBlank()) {
            throw new IllegalArgumentException("map.yaml must contain a non-blank 'name'");
        }
        if (mapRepo.findByName(name).isPresent()) {
            throw new IllegalArgumentException("A map named '" + name + "' already exists");
        }

        @SuppressWarnings("unchecked")
        List<Map<String, Object>> storesDef = (List<Map<String, Object>>)
                yaml.readValue(storesYaml, Map.class).get("stores");
        @SuppressWarnings("unchecked")
        List<Map<String, Object>> zonesDef = (List<Map<String, Object>>)
                yaml.readValue(zonesYaml, Map.class).get("zones");
        @SuppressWarnings("unchecked")
        List<Map<String, Object>> suppliersDef = (List<Map<String, Object>>)
                yaml.readValue(suppliersYaml, Map.class).get("suppliers");

        if (storesDef == null || storesDef.isEmpty()) throw new IllegalArgumentException("stores.yaml must list at least one store");
        if (zonesDef == null || zonesDef.isEmpty()) throw new IllegalArgumentException("zones.yaml must list at least one zone");
        if (suppliersDef == null || suppliersDef.isEmpty()) throw new IllegalArgumentException("suppliers.yaml must list at least one supplier");

        for (Map<String, Object> s : suppliersDef) {
            String category = (String) s.get("productCategory");
            String quality = (String) s.get("qualityTier");
            String sName = (String) s.get("name");
            if (!productCatalog.contains(category, quality)) {
                throw new IllegalArgumentException("Supplier '" + sName
                        + "' references unknown product/quality: " + category + "/" + quality);
            }
        }

        GameMap map = new GameMap();
        map.setName(name);
        map.setDescription(description);
        map.setCreatedAt(Instant.now());

        List<Store> stores = new ArrayList<>();
        Map<String, Store> storeByName = new LinkedHashMap<>();
        for (Map<String, Object> s : storesDef) {
            Store store = new Store();
            store.setName((String) s.get("name"));
            store.setShelfCapacity((Integer) s.get("shelfCapacity"));
            store.setCurrentRating(gameProps.getInitialRating());
            stores.add(store);
            storeByName.put(store.getName(), store);
        }

        List<Zone> zones = new ArrayList<>();
        for (Map<String, Object> z : zonesDef) {
            Zone zone = new Zone();
            zone.setName((String) z.get("name"));
            zone.setPopulation((Integer) z.get("population"));
            zone.setMap(map);
            @SuppressWarnings("unchecked")
            List<String> storeNames = (List<String>) z.get("stores");
            List<Store> zoneStores = storeNames.stream()
                    .map(sn -> {
                        Store st = storeByName.get(sn);
                        if (st == null) throw new IllegalArgumentException("Zone references unknown store: " + sn);
                        return st;
                    })
                    .toList();
            zone.setStores(zoneStores);
            zones.add(zone);
        }

        List<Supplier> suppliers = new ArrayList<>();
        for (Map<String, Object> s : suppliersDef) {
            Supplier supplier = new Supplier();
            supplier.setName((String) s.get("name"));
            supplier.setProductCategory((String) s.get("productCategory"));
            supplier.setQualityTier((String) s.get("qualityTier"));
            supplier.setPricePerUnit(((Number) s.get("pricePerUnit")).longValue());
            supplier.setCapacityPerTick((Integer) s.get("capacityPerTick"));
            supplier.setUsedCapacity(0);
            supplier.setMap(map);
            suppliers.add(supplier);
        }

        // Apply the same bounds as startup before persisting any uploaded map data.
        try {
            MapNumericValidator.validate(stores, zones, suppliers, gameProps, productCatalog.productVariantCount());
        } catch (IllegalStateException e) {
            throw new IllegalArgumentException(e.getMessage(), e);
        }
        // Resolve collisions against every stored map, reserving unused incoming names too.
        var storeNames = uniqueNames(stores.stream().map(Store::getName).toList(),
            storeRepo.findAll().stream().map(Store::getName).toList(), "store");
        var zoneNames = uniqueNames(zones.stream().map(Zone::getName).toList(),
            zoneRepo.findAll().stream().map(Zone::getName).toList(), "zone");
        var supplierNames = uniqueNames(suppliers.stream().map(Supplier::getName).toList(),
            supplierRepo.findAll().stream().map(Supplier::getName).toList(), "supplier");
        stores.forEach(store -> store.setName(storeNames.getOrDefault(store.getName(), store.getName())));
        zones.forEach(zone -> zone.setName(zoneNames.getOrDefault(zone.getName(), zone.getName())));
        suppliers.forEach(supplier -> supplier.setName(supplierNames.getOrDefault(supplier.getName(), supplier.getName())));
        map.setArchive(storeNames.isEmpty() && zoneNames.isEmpty() && supplierNames.isEmpty() ? file.getBytes()
            : renameArchive(entries, yaml, storeNames, zoneNames, supplierNames));
        mapRepo.save(map);
        stores.forEach(storeRepo::save);
        zones.forEach(zoneRepo::save);
        suppliers.forEach(supplierRepo::save);

        return map;
    }

    private static Map<String, String> uniqueNames(List<String> incoming, List<String> existing, String kind) {
        var occupied = new HashSet<>(existing);
        var taken = new HashSet<>(occupied);
        taken.addAll(incoming);
        var renamed = new LinkedHashMap<String, String>();
        for (String name : new LinkedHashSet<>(incoming)) {
            if (!occupied.contains(name)) continue;
            var match = Pattern.compile("^(.*) ([0-9]+)$").matcher(name);
            boolean numbered = match.matches();
            String base = numbered ? match.group(1) : name;
            BigInteger number = numbered ? new BigInteger(match.group(2)).add(BigInteger.ONE).max(BigInteger.TWO) : BigInteger.TWO;
            String candidate;
            do {
                String suffix = " " + number;
                if (suffix.length() > 100) throw new IllegalArgumentException("Numbered " + kind + " name exceeds 100 characters");
                int end = Math.min(base.length(), 100 - suffix.length());
                if (end > 0 && Character.isHighSurrogate(base.charAt(end - 1))) end--;
                candidate = base.substring(0, end) + suffix;
                number = number.add(BigInteger.ONE);
            } while (!taken.add(candidate));
            renamed.put(name, candidate);
        }
        return renamed;
    }

    private byte[] renameArchive(Map<String, byte[]> entries, ObjectMapper yaml, Map<String, String> stores,
                               Map<String, String> zones, Map<String, String> suppliers) throws IOException {
        var json = new ObjectMapper();
        renameArchiveEntry(entries, "stores.yaml", yaml, "stores", stores, "", Map.of());
        renameArchiveEntry(entries, "zones.yaml", yaml, "zones", zones, "stores", stores);
        renameArchiveEntry(entries, "suppliers.yaml", yaml, "suppliers", suppliers, "", Map.of());
        renameArchiveEntry(entries, "stores-geo.json", json, null, stores, "zones", zones);
        renameArchiveEntry(entries, "zones-geo.json", json, null, zones, "", Map.of());
        // generation.json records the original inputs; it contains name pools, not entity references.
        var bytes = new ByteArrayOutputStream();
        try (var zip = new ZipOutputStream(bytes)) {
            for (var entry : entries.entrySet()) {
                zip.putNextEntry(new ZipEntry(entry.getKey()));
                zip.write(entry.getValue());
                zip.closeEntry();
            }
        }
        byte[] archive = bytes.toByteArray();
        readZip(new ByteArrayInputStream(archive));
        return archive;
    }

    private static void renameArchiveEntry(Map<String, byte[]> entries, String filename, ObjectMapper mapper,
                                          String list, Map<String, String> names, String references,
                                          Map<String, String> referenceNames) throws IOException {
        if (!entries.containsKey(filename) || (names.isEmpty() && referenceNames.isEmpty())) return;
        var document = mapper.readTree(entries.get(filename));
        boolean changed = false;
        for (var item : list == null ? document : document.path(list)) {
            String name = names.get(item.path("name").asText());
            if (name != null) { ((ObjectNode) item).put("name", name); changed = true; }
            if (item.path(references) instanceof ArrayNode members) {
                for (int i = 0; i < members.size(); i++) {
                    String member = referenceNames.get(members.get(i).asText());
                    if (member != null) { members.set(i, member); changed = true; }
                }
            }
        }
        if (changed) entries.put(filename, mapper.writeValueAsBytes(document));
    }

    @Transactional(readOnly = true)
    public List<MapSummaryResponse> listMaps() {
        return mapRepo.findAll().stream()
                .map(this::toSummary)
                .toList();
    }

    @Transactional(readOnly = true)
    public MapSummaryResponse getMap(Long id) {
        GameMap map = mapRepo.findById(id)
                .orElseThrow(() -> new IllegalArgumentException("Map not found: " + id));
        return toSummary(map);
    }

    @Transactional(readOnly = true)
    public byte[] getArchive(Long id) {
        GameMap map = mapRepo.findById(id)
                .orElseThrow(() -> new NoSuchElementException("Map not found: " + id));
        byte[] archive = map.getArchive();
        if (archive == null) throw new NoSuchElementException("No uploaded archive is available for map: " + id);
        return archive;
    }

    @Transactional(readOnly = true)
    @Cacheable(cacheNames = "mapRendererData", sync = true)
    public Map<String, Object> getRendererData(long id) throws IOException {
        GameMap map = mapRepo.findById(id).orElseThrow(() -> new NoSuchElementException("Map not found: " + id));
        if (map.getArchive() == null) return null;
        Map<String, byte[]> entries = readZip(new ByteArrayInputStream(map.getArchive()));
        if (java.util.stream.Stream.of("outline.json", "stores-geo.json", "zones-geo.json").noneMatch(entries::containsKey)) return null;
        ObjectMapper json = new ObjectMapper();
        return Map.of(
                "outline", json.readValue(requireEntry(entries, "outline.json"), Map.class),
                "stores", json.readValue(requireEntry(entries, "stores-geo.json"), List.class),
                "zones", json.readValue(requireEntry(entries, "zones-geo.json"), List.class));
    }

    @Transactional(readOnly = true)
    public Map<String, Object> getGameConfiguration(long id) throws IOException {
        Map<String, byte[]> entries = readZip(new ByteArrayInputStream(getArchive(id)));
        byte[] generation = entries.get("generation.json");
        if (generation == null) throw new NoSuchElementException("This map has no saved game configuration.");
        Object value = new ObjectMapper().readValue(generation, Map.class).get("gameConfiguration");
        if (!(value instanceof Map<?, ?> configuration))
            throw new NoSuchElementException("This map has no saved game configuration.");
        @SuppressWarnings("unchecked") Map<String, Object> result = (Map<String, Object>) configuration;
        return result;
    }

    @Transactional
    public void deleteMap(Long id) {
        GameMap map = mapRepo.findById(id)
                .orElseThrow(() -> new IllegalArgumentException("Map not found: " + id));
        if ("Default".equals(map.getName())) {
            throw new IllegalArgumentException("The Default map cannot be deleted");
        }
        try {
            List<Zone> zones = zoneRepo.findByMap(map);
            Set<Store> stores = new java.util.HashSet<>();
            for (Zone zone : zones) {
                stores.addAll(zone.getStores());
                // Keep Hibernate's managed collection; merging an immutable replacement fails.
                zone.getStores().clear();
            }
            zoneRepo.deleteAll(zones);
            storeRepo.deleteAll(stores);
            supplierRepo.deleteAll(supplierRepo.findByMap(map));
            mapRepo.delete(map);
            // Flush inside the method so reference conflicts become a handled response before commit.
            mapRepo.flush();
        } catch (org.springframework.dao.DataIntegrityViolationException referenced) {
            throw GameRuleException.conflict("MAP_IN_USE",
                "Map is referenced by saved games or activity and cannot be deleted");
        }
    }

    private MapSummaryResponse toSummary(GameMap map) {
        List<Zone> zones = zoneRepo.findByMap(map);
        Set<Store> stores = new java.util.HashSet<>();
        zones.forEach(z -> stores.addAll(z.getStores()));
        int supplierCount = supplierRepo.findByMap(map).size();
        return new MapSummaryResponse(
                map.getId(), map.getName(), map.getDescription(),
                zones.size(), stores.size(), supplierCount, map.getCreatedAt());
    }

    private Map<String, byte[]> readZip(InputStream in) throws IOException {
        Map<String, byte[]> entries = new HashMap<>();
        long total = 0; int count = 0;
        try (ZipInputStream zip = new ZipInputStream(in)) {
            ZipEntry entry;
            while ((entry = zip.getNextEntry()) != null) {
                if (++count > security.getMaxZipEntries()) throw zipLimit("ZIP entry count exceeds the configured limit");
                String name = entry.getName();
                if (entry.isDirectory() || !ZIP_FILES.contains(name))
                    throw new IllegalArgumentException("Unexpected ZIP member: only map.yaml, stores.yaml, zones.yaml, suppliers.yaml, generation.json, outline.json, stores-geo.json and zones-geo.json at the archive root are allowed");
                if (entries.containsKey(name)) throw new IllegalArgumentException("Duplicate ZIP member: " + name);
                if (entry.getSize() > security.getMaxZipEntryBytes()) throw zipLimit("ZIP member exceeds the uncompressed file limit");
                var bytes = new java.io.ByteArrayOutputStream();
                byte[] buffer = new byte[8192]; int read; long size = 0;
                while ((read = zip.read(buffer)) != -1) {
                    size += read; total += read;
                    if (size > security.getMaxZipEntryBytes()) throw zipLimit("ZIP member exceeds the uncompressed file limit");
                    if (total > security.getMaxZipTotalBytes()) throw zipLimit("ZIP exceeds the total uncompressed byte limit");
                    bytes.write(buffer, 0, read);
                }
                entries.put(name, bytes.toByteArray());
                zip.closeEntry();
            }
        }
        return entries;
    }
    private static GameRuleException zipLimit(String message) {
        return new GameRuleException(org.springframework.http.HttpStatus.PAYLOAD_TOO_LARGE, "ZIP_LIMIT", message);
    }

    private static byte[] requireEntry(Map<String, byte[]> entries, String filename) {
        byte[] data = entries.get(filename);
        if (data == null) throw new IllegalArgumentException("ZIP must contain: " + filename);
        return data;
    }
}
