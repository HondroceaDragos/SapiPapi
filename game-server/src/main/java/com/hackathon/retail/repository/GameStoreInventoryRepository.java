package com.hackathon.retail.repository;

import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.GameStoreInventory;
import org.springframework.data.jpa.repository.JpaRepository;

import java.util.List;

public interface GameStoreInventoryRepository extends JpaRepository<GameStoreInventory, Long> {
    List<GameStoreInventory> findByGame(Game game);
    void deleteByGame(Game game);
}
