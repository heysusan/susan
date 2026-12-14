import { type BudgetGateway, BudgetBoard } from '../application/budget';
import { HttpBudgetGateway } from '../infrastructure/http-budget-gateway';

let board: BudgetBoard | null = null;

/** Racine de composition du budget : les tests y injectent un double de la passerelle. */
export function configureBudget(gateway: BudgetGateway): void {
  board = new BudgetBoard(gateway);
}

export function budgetBoard(): BudgetBoard {
  board ??= new BudgetBoard(new HttpBudgetGateway());
  return board;
}
