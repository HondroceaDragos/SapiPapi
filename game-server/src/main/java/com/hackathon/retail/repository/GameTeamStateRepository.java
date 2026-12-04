package com.hackathon.retail.repository;

import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.GameTeamState;
import com.hackathon.retail.domain.Team;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;

import java.util.List;
import java.util.Optional;

public interface GameTeamStateRepository extends JpaRepository<GameTeamState, Long> {
    boolean existsByTeamId(Long teamId);
    @Query("select distinct s.team.id from GameTeamState s")
    List<Long> findAssignedTeamIds();
    @Query("SELECT s FROM GameTeamState s JOIN FETCH s.team WHERE s.game = :game")
    List<GameTeamState> findByGame(@Param("game") Game game);
    Optional<GameTeamState> findByGameAndTeam(Game game, Team team);
    long countByGameAndActiveTrueAndTeamNameNot(Game game, String teamName);
    @Modifying
    @Query("DELETE FROM GameTeamState s WHERE s.game = :game")
    void deleteByGame(@Param("game") Game game);
}
