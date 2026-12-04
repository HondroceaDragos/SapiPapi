package com.hackathon.retail.repository;
import com.hackathon.retail.domain.GameMap;
import com.hackathon.retail.domain.Supplier;
import org.springframework.data.jpa.repository.JpaRepository;
import java.util.List;
public interface SupplierRepository extends JpaRepository<Supplier, Long> {
    List<Supplier> findByMap(GameMap map);
}

