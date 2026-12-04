package com.hackathon.retail.repository;

import com.hackathon.retail.domain.StorePricingHistory;
import org.springframework.data.jpa.repository.JpaRepository;

import java.util.List;
import org.springframework.data.domain.Pageable;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.jpa.repository.Modifying;

public interface StorePricingHistoryRepository extends JpaRepository<StorePricingHistory, Long> {
    List<StorePricingHistory> findByStoreId(Long storeId);

    @Query("select p.id from StorePricingHistory p where p.store.id = :storeId "
        + "and p.productCategory = :category and p.qualityTier = :quality order by p.id desc")
    List<Long> findRecentIds(long storeId, String category, String quality, Pageable page);

    @Modifying(flushAutomatically = true)
    @Query("delete from StorePricingHistory p where p.store.id = :storeId "
        + "and p.productCategory = :category and p.qualityTier = :quality and p.id < :oldestKept")
    int deleteOlder(long storeId, String category, String quality, long oldestKept);
}
