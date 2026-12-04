package com.hackathon.retail.repository;
import com.hackathon.retail.domain.GameMap;
import com.hackathon.retail.domain.Zone;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;
import java.util.List;
public interface ZoneRepository extends JpaRepository<Zone, Long> {
    @Query("SELECT DISTINCT z FROM Zone z JOIN z.stores s WHERE s.id = :storeId")
    List<Zone> findByStoreId(Long storeId);
    List<Zone> findByMap(GameMap map);

    // Eager-load each zone's stores and their owners in one query so the per-tick shopping
    // loop doesn't lazy-load zone.getStores() / store.getOwner() per zone/store.
    @Query("SELECT DISTINCT z FROM Zone z LEFT JOIN FETCH z.stores s LEFT JOIN FETCH s.owner ORDER BY z.id")
    List<Zone> findAllWithStores();

    @Query("SELECT DISTINCT z FROM Zone z LEFT JOIN FETCH z.stores s LEFT JOIN FETCH s.owner WHERE z.id IN :ids ORDER BY z.id")
    List<Zone> findWithStoresByIdIn(java.util.Collection<Long> ids);
}
