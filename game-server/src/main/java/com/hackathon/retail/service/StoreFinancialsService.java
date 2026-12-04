package com.hackathon.retail.service;

import com.hackathon.retail.repository.TransactionRepository;
import org.springframework.stereotype.Service;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.Map;

@Service
public class StoreFinancialsService {
    private static final int WINDOW_TICKS = 5;
    private final TransactionRepository transactionRepo;

    public StoreFinancialsService(TransactionRepository transactionRepo) {
        this.transactionRepo = transactionRepo;
    }

    public Map<Long, Map<String, Object>> summarize(Collection<Long> storeIds, long tick) {
        Map<Long, Map<String, Object>> summaries = new LinkedHashMap<>();
        for (Long storeId : storeIds) {
            summaries.put(storeId, summary(tick, 0L, 0L, 0L));
        }
        if (storeIds.isEmpty()) return summaries;
        for (TransactionRepository.StoreRevenue revenue : transactionRepo.summarizeRevenueByStoreIds(
                storeIds, tick, tick - WINDOW_TICKS, tick - 2L * WINDOW_TICKS)) {
            summaries.put(revenue.getStoreId(), summary(tick, revenue.getTotalRevenue(),
                revenue.getRecentRevenue(), revenue.getPreviousRevenue()));
        }
        return summaries;
    }

    private Map<String, Object> summary(long tick, long total, long recent, long previous) {
        return Map.of("tick", tick, "windowTicks", WINDOW_TICKS,
            "totalRevenue", total, "recentRevenue", recent, "previousRevenue", previous);
    }
}
