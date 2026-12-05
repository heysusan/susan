# Spec Delta

## Purpose

Capacité factice qui permet de valider un change dans l'essai de bout en bout d'un item suivi.

## ADDED Requirements

### Requirement: Essai de bout en bout
Le système SHALL suivre un item du backlog à sa fin.

#### Scenario: Item terminé
- **WHEN** la PR de l'item est fusionnée
- **THEN** l'item est terminé
