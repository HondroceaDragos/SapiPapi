package com.hackathon.retail.repository;
import com.hackathon.retail.domain.ShelfInventory;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;
import java.util.Collection;
import java.util.List;
import java.util.Optional;
public interface ShelfInventoryRepository extends JpaRepository<ShelfInventory, Long> {
    List<ShelfInventory> findByStoreId(Long storeId);
    @Query("SELECT s FROM ShelfInventory s WHERE s.store.id IN :storeIds")
    List<ShelfInventory> findByStoreIdIn(Collection<Long> storeIds);
    Optional<ShelfInventory> findByStoreIdAndProductCategoryAndQualityTier(
        Long storeId, String productCategory, String qualityTier);
    @Query("SELECT SUM(s.quantity) FROM ShelfInventory s WHERE s.store.id = :storeId")
    Integer sumQuantityByStoreId(Long storeId);
}
