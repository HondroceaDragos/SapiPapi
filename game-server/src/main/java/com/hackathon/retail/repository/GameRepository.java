package com.hackathon.retail.repository;

import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.GameStatus;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;

import java.util.List;
import java.util.Optional;

public interface GameRepository extends JpaRepository<Game, Long> {
    Optional<Game> findTopByStatusNotInOrderByIdDesc(List<GameStatus> excludedStatuses);
    Optional<Game> findTopByStatusInOrderByIdDesc(List<GameStatus> statuses);
    Optional<Game> findTopByOrderByIdDesc();
    List<Game> findAllByOrderByIdDesc();

    @Modifying(clearAutomatically = true)
    @Query("UPDATE Game g SET g.currentTick = g.currentTick + 1 WHERE g.id = :id")
    void incrementCurrentTick(@Param("id") Long id);

    @Query("SELECT g.currentTick FROM Game g WHERE g.id = :id")
    long findCurrentTickById(@Param("id") Long id);

    @Query("SELECT DISTINCT g.competitionLabel FROM Game g WHERE g.competitionLabel IS NOT NULL ORDER BY g.competitionLabel ASC")
    List<String> findDistinctCompetitionLabels();

    List<Game> findByCompetitionLabelOrderByIdAsc(String competitionLabel);
}
