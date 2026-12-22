#!/bin/bash
# Pokreće AI Gateway jednom naredbom: po potrebi otvori SSH tunel prema
# serverskom Studiju, provjeri da dashboard odgovara, pa pokrene Next.js app.
#
# Prva priprema (jednom): u .env.local dodaj liniju
#   SSH_TUNNEL_HOST=korisnik@adresa_servera
set -e

cd "$(dirname "$0")"

if [ -f .env.local ]; then
  export $(grep -E '^SSH_TUNNEL_HOST=' .env.local | xargs) 2>/dev/null || true
fi

if [ -z "$SSH_TUNNEL_HOST" ]; then
  echo "Nedostaje SSH_TUNNEL_HOST."
  echo "Dodaj u .env.local liniju, npr.: SSH_TUNNEL_HOST=agent@1.2.3.4"
  exit 1
fi

if curl -fsS --max-time 2 http://127.0.0.1:8091/api/status >/dev/null 2>&1; then
  echo "Tunel je već otvoren, preskačem."
else
  echo "Otvaram SSH tunel prema $SSH_TUNNEL_HOST..."
  ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8091:127.0.0.1:8091 -f "$SSH_TUNNEL_HOST"
  sleep 1
  if ! curl -fsS --max-time 3 http://127.0.0.1:8091/api/status >/dev/null 2>&1; then
    echo "Upozorenje: tunel je otvoren, ali dashboard ne odgovara."
    echo "Provjeri server: ssh $SSH_TUNNEL_HOST 'sudo systemctl status agent-dashboard'"
  fi
fi

npm run dev
