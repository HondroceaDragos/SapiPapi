package com.hackathon.retail.repository;

import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.GameSupplierState;
import com.hackathon.retail.domain.Supplier;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;

import java.util.List;
import java.util.Optional;

public interface GameSupplierStateRepository extends JpaRepository<GameSupplierState, Long> {
    @Query("SELECT s FROM GameSupplierState s JOIN FETCH s.supplier WHERE s.game = :game")
    List<GameSupplierState> findByGame(@Param("game") Game game);
    Optional<GameSupplierState> findByGameAndSupplier(Game game, Supplier supplier);
    @Modifying
    @Query("DELETE FROM GameSupplierState s WHERE s.game = :game")
    void deleteByGame(@Param("game") Game game);
}
