package com.hackathon.retail.repository;

import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.GameStorePricing;
import org.springframework.data.jpa.repository.JpaRepository;

import java.util.List;

public interface GameStorePricingRepository extends JpaRepository<GameStorePricing, Long> {
    List<GameStorePricing> findByGame(Game game);
    void deleteByGame(Game game);
}
