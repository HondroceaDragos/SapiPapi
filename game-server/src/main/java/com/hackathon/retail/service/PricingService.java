package com.hackathon.retail.service;

import com.hackathon.retail.config.ProductCatalog;
import com.hackathon.retail.config.GameMutation;
import com.hackathon.retail.config.SecurityProperties;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.data.domain.PageRequest;
import com.hackathon.retail.domain.*;
import com.hackathon.retail.repository.*;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

@Service
public class PricingService {
    @org.springframework.beans.factory.annotation.Autowired private GameScopeService scope;
    private static final Logger log = LoggerFactory.getLogger(PricingService.class);
    private final StorePricingRepository pricingRepo;
    private final StorePricingHistoryRepository pricingHistoryRepo;
    private final StoreRepository storeRepo;
    private final ProductCatalog productCatalog;
    private final GameStateService gameStateService;
    private final SecurityProperties security;

    public PricingService(StorePricingRepository pricingRepo,
                          StorePricingHistoryRepository pricingHistoryRepo,
                          StoreRepository storeRepo, ProductCatalog productCatalog,
                          GameStateService gameStateService) {
        this(pricingRepo, pricingHistoryRepo, storeRepo, productCatalog, gameStateService, new SecurityProperties());
    }

    @Autowired
    public PricingService(StorePricingRepository pricingRepo, StorePricingHistoryRepository pricingHistoryRepo,
            StoreRepository storeRepo, ProductCatalog productCatalog, GameStateService gameStateService,
            SecurityProperties security) {
        this.pricingRepo = pricingRepo;
        this.pricingHistoryRepo = pricingHistoryRepo;
        this.storeRepo = storeRepo;
        this.productCatalog = productCatalog;
        this.gameStateService = gameStateService;
        this.security = security;
    }

    @GameMutation
    @Transactional
    public StorePricing setPrice(Team team, long storeId, String productCategory,
                                  String qualityTier, long price) {
        GamePhase phase = gameStateService.getPhase();
        if (phase != GamePhase.AUCTION && phase != GamePhase.PLAYING) {
            throw GameRuleException.conflict("WRONG_PHASE", "Prices can only change during AUCTION or PLAYING");
        }
        if (scope != null) { scope.requireParticipant(team); scope.requireStore(storeId); }
        Store store = storeRepo.findById(storeId)
            .orElseThrow(() -> new IllegalArgumentException("Store not found: " + storeId));
        if (store.getOwner() == null || !java.util.Objects.equals(store.getOwner().getId(), team.getId())) {
            throw new IllegalArgumentException("Team does not own store " + storeId);
        }
        if (price < 1) {
            throw new IllegalArgumentException("Price must be at least 1");
        }
        if (productCategory == null || productCategory.isBlank()
            || qualityTier == null || qualityTier.isBlank()) {
            throw new IllegalArgumentException("Product category and quality tier must be provided");
        }
        if (!productCatalog.contains(productCategory, qualityTier)) {
            throw new IllegalArgumentException("Unknown product category and quality tier: "
                + productCategory + "/" + qualityTier);
        }
        StorePricing pricing = pricingRepo
            .findByStoreIdAndProductCategoryAndQualityTier(storeId, productCategory, qualityTier)
            .orElseGet(() -> {
                StorePricing p = new StorePricing();
                p.setStore(store);
                p.setProductCategory(productCategory);
                p.setQualityTier(qualityTier);
                return p;
            });
        if (pricing.getId() != null && pricing.getPrice() == price) return pricing;
        pricing.setPrice(price);
        pricingRepo.save(pricing);
        log.atDebug().log("price set: store={} sku={}/{} price={}", storeId, productCategory, qualityTier, price);

        StorePricingHistory history = new StorePricingHistory();
        history.setStore(store);
        history.setProductCategory(productCategory);
        history.setQualityTier(qualityTier);
        history.setPrice(price);
        history.setTick(gameStateService.getCurrentTick());
        pricingHistoryRepo.save(history);
        int retained = security.getPricingHistoryPerVariant();
        var recentIds = pricingHistoryRepo.findRecentIds(storeId, productCategory, qualityTier,
            PageRequest.of(0, retained + 1));
        if (recentIds.size() > retained) {
            pricingHistoryRepo.deleteOlder(storeId, productCategory, qualityTier, recentIds.get(retained - 1));
        }

        return pricing;
    }
}
