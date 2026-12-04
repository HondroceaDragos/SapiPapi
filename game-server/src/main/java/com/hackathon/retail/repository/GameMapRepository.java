package com.hackathon.retail.repository;

import com.hackathon.retail.domain.GameMap;
import org.springframework.data.jpa.repository.JpaRepository;
import java.util.Optional;

public interface GameMapRepository extends JpaRepository<GameMap, Long> {
    Optional<GameMap> findByName(String name);
}
