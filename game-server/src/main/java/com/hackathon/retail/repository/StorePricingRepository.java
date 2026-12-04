package com.hackathon.retail.repository;
import com.hackathon.retail.domain.StorePricing;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;
import java.util.Collection;
import java.util.List;
import java.util.Optional;
public interface StorePricingRepository extends JpaRepository<StorePricing, Long> {
    List<StorePricing> findByStoreId(Long storeId);
    @Query("SELECT p FROM StorePricing p WHERE p.store.id IN :storeIds")
    List<StorePricing> findByStoreIdIn(Collection<Long> storeIds);
    Optional<StorePricing> findByStoreIdAndProductCategoryAndQualityTier(
        Long storeId, String productCategory, String qualityTier);

    interface PublicStorePrice {
        Long getStoreId();
        String getProductCategory();
        String getQualityTier();
        long getPrice();
    }

    @Query("""
        SELECT p.store.id AS storeId, p.productCategory AS productCategory,
            p.qualityTier AS qualityTier, p.price AS price
        FROM StorePricing p WHERE p.store.id IN :storeIds
        """)
    List<PublicStorePrice> findPublicPricingByStoreIds(Collection<Long> storeIds);
}
