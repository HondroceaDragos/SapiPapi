package com.hackathon.retail.config;

import com.hackathon.retail.domain.Store;
import com.hackathon.retail.domain.Supplier;
import com.hackathon.retail.domain.Zone;
import java.math.BigInteger;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;

/** Conservative bounds for the int demand accumulators used by SimulationEngine. */
public final class MapNumericValidator {
    private static final BigInteger INT_LIMIT = BigInteger.valueOf(Integer.MAX_VALUE);

    public static void validate(List<Store> stores, List<Zone> zones, List<Supplier> suppliers,
                                GameProperties props, long productVariants) {
        Map<String, BigInteger> demandByStore = new HashMap<>();
        for (Store store : stores) {
            require(store.getShelfCapacity() > 0, "Store '" + store.getName() + "': shelfCapacity must be positive");
            require(Double.isFinite(store.getCurrentRating())
                    && store.getCurrentRating() >= props.getMinRating()
                    && store.getCurrentRating() <= props.getMaxRating(),
                "Store '" + store.getName() + "': currentRating must be finite and within min-rating/max-rating");
            require(demandByStore.putIfAbsent(store.getName(), BigInteger.ZERO) == null,
                "Duplicate store name: " + store.getName());
        }
        validateSuppliers(suppliers, props);
        for (Zone zone : zones) {
            String location = "Zone '" + zone.getName() + "': ";
            require(zone.getPopulation() >= 0, location + "population must be non-negative");
            require(Double.isFinite(zone.getPopulation() * props.getMaxRating())
                    && Double.isFinite(zone.getStores().size() * props.getMaxRating()),
                location + "population/store count combined with game.max-rating exceeds the numeric range");
            double rawDemand = zone.getPopulation() * props.getDemandPerCustomer();
            require(Double.isFinite(rawDemand) && rawDemand >= 0,
                location + "population * game.demand-per-customer must be finite and non-negative");
            long demand = Math.round(rawDemand);
            require(demand <= Integer.MAX_VALUE,
                location + "rounded population * game.demand-per-customer = " + demand
                    + " exceeds the demand limit " + Integer.MAX_VALUE);
            // One owner can receive all of a zone's traffic. Each stocked product can contribute
            // up to this whole pool to willingTotal, even when little or no stock remains.
            BigInteger productDemand = BigInteger.valueOf(demand).multiply(BigInteger.valueOf(productVariants));
            require(productDemand.compareTo(INT_LIMIT) <= 0,
                location + "maximum demand across " + productVariants + " catalog product variants = "
                    + productDemand + " exceeds the demand limit " + Integer.MAX_VALUE);
            var seen = new HashSet<String>();
            for (Store store : zone.getStores()) {
                String name = store.getName();
                require(demandByStore.containsKey(name), location + "unknown store '" + name + "'");
                require(seen.add(name), location + "duplicate store '" + name + "'");
                BigInteger total = demandByStore.get(name).add(BigInteger.valueOf(demand));
                require(total.compareTo(INT_LIMIT) <= 0, "Store '" + name
                    + "': combined maximum demand across its zones = " + total
                    + " exceeds the demand limit " + Integer.MAX_VALUE);
                demandByStore.put(name, total);
            }
        }
    }

    static void validateSuppliers(List<Supplier> suppliers, GameProperties props) {
        for (Supplier supplier : suppliers) {
            String location = "Supplier '" + supplier.getName() + "': ";
            require(supplier.getCapacityPerTick() > 0, location + "capacityPerTick must be positive");
            require(supplier.getUsedCapacity() >= 0 && supplier.getUsedCapacity() <= supplier.getCapacityPerTick(),
                location + "usedCapacity must be between 0 and capacityPerTick");
            require(supplier.getPricePerUnit() > 0, location + "pricePerUnit must be positive");
            require(Double.isFinite(supplier.getPricePerUnit() * props.getDemandElasticityK()),
                location + "pricePerUnit * game.demand-elasticity-k exceeds the numeric range");
        }
    }

    private static void require(boolean condition, String message) {
        if (!condition) throw new IllegalStateException("Invalid numeric map configuration: " + message);
    }
}
