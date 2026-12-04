package com.hackathon.retail.repository;

import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.GameStoreState;
import com.hackathon.retail.domain.Store;
import com.hackathon.retail.domain.Team;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;

import java.util.List;
import java.util.Optional;

public interface GameStoreStateRepository extends JpaRepository<GameStoreState, Long> {
    boolean existsByOwnerId(Long teamId);
    @Query("select distinct s.owner.id from GameStoreState s where s.owner is not null")
    List<Long> findOwnerTeamIds();
    @Query("SELECT s FROM GameStoreState s JOIN FETCH s.store WHERE s.game = :game")
    List<GameStoreState> findByGame(@Param("game") Game game);
    Optional<GameStoreState> findByGameAndStore(Game game, Store store);
    List<GameStoreState> findByGameAndOwner(Game game, Team owner);
    List<GameStoreState> findByGameAndOwnerIsNull(Game game);
    @Modifying
    @Query("DELETE FROM GameStoreState s WHERE s.game = :game")
    void deleteByGame(@Param("game") Game game);
}
