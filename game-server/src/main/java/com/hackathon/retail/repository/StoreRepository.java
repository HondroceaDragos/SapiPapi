package com.hackathon.retail.repository;
import com.hackathon.retail.domain.Store;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;
import java.util.Collection;
import java.util.List;
public interface StoreRepository extends JpaRepository<Store, Long> {
    boolean existsByOwnerId(Long teamId);
    @Query("select distinct s.owner.id from Store s where s.owner is not null")
    List<Long> findOwnerTeamIds();
    List<Store> findByOwnerIsNull();
    List<Store> findByOwnerId(Long ownerId);

    // Fetch the owner so callers can group by owner id without an N+1 proxy load.
    @Query("SELECT s FROM Store s JOIN FETCH s.owner o WHERE o.id IN :ownerIds")
    List<Store> findByOwnerIdIn(Collection<Long> ownerIds);
}
