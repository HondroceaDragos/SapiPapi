package com.hackathon.retail.repository;
import com.hackathon.retail.domain.Transaction;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;
import java.util.Collection;
import java.util.List;
public interface TransactionRepository extends JpaRepository<Transaction, Long> {
    @Query("SELECT SUM(t.revenue) FROM Transaction t WHERE t.store.owner.id = :teamId")
    Long sumRevenueByTeamId(Long teamId);

    interface StoreRevenue {
        Long getStoreId();
        Long getTotalRevenue();
        Long getRecentRevenue();
        Long getPreviousRevenue();
    }

    @Query("""
        SELECT t.store.id AS storeId, SUM(t.revenue) AS totalRevenue,
            SUM(CASE WHEN t.tick > :recentStart THEN t.revenue ELSE 0 END) AS recentRevenue,
            SUM(CASE WHEN t.tick > :previousStart AND t.tick <= :recentStart
                THEN t.revenue ELSE 0 END) AS previousRevenue
        FROM Transaction t
        WHERE t.store.id IN :storeIds AND t.tick <= :tick
        GROUP BY t.store.id
        """)
    List<StoreRevenue> summarizeRevenueByStoreIds(Collection<Long> storeIds, long tick,
                                                long recentStart, long previousStart);
}
