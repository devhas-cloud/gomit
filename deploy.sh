#!/bin/bash
# Build image gomit tanpa cache
mkdir -p logs csv config
chmod 777 logs csv config
docker-compose build --no-cache gomit

# Start semua service di background
docker-compose up -d

# sleep 5
# docker exec -it db_gomit service mysql start