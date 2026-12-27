package lab

// appTask is a small application to build, with its acceptance tests.
type appTask struct {
	ID   string
	Text string
	// Tests are run one by one, each on a fresh copy of the module.
	Tests []string
	// Spec and Logic are a reference solution, used only to check the tests.
	Spec  string
	Logic map[string]string
}

// appContract is common to all the tasks: the shape of the module.
const appContract = `The module keeps its data in memory. For every entity x with fields a and b it has:
add_x(a, b): stores a new x and returns its id; ids are 1, 2, 3...
get_x(id): a dict with "id" and the fields, or None
list_x(): all of them, in order of id
update_x(id, **fields): changes some fields
delete_x(id): removes it`

var appTasks = []appTask{
	{ID: "tournament",
		Text: `A chess tournament. Entities: player (name, rating) and match (white, black, result), where white and black are player ids and result is "1-0", "0-1", "1/2", or "" when not played yet.
Functions:
points(player_id): 1 for each win, 0.5 for each draw
standings(): a list of (name, points) for all players, most points first; ties by higher rating
pairings(): a list of (name, name): in the order of the standings, first with second, third with fourth and so on; an odd last player is left out`,
		Spec: "entity player name:text rating:int\nentity match white:int black:int result:text\nlogic points(player_id)\nlogic standings()\nlogic pairings()\n",
		Logic: map[string]string{
			"points":    "def points(player_id):\n    t = 0\n    for m in list_match():\n        if m['result'] == '1/2' and player_id in (m['white'], m['black']):\n            t += 0.5\n        if m['result'] == '1-0' and m['white'] == player_id or m['result'] == '0-1' and m['black'] == player_id:\n            t += 1\n    return t\n",
			"standings": "def standings():\n    ps = sorted(list_player(), key=lambda p: (-points(p['id']), -p['rating']))\n    return [(p['name'], points(p['id'])) for p in ps]\n",
			"pairings":  "def pairings():\n    n = [x[0] for x in standings()]\n    return list(zip(n[::2], n[1::2]))\n",
		},
		Tests: []string{
			"assert add_player('Ann', 1800) == 1\nassert add_player('Bob', 1700) == 2\nassert get_player(2) == {'id': 2, 'name': 'Bob', 'rating': 1700}",
			"add_player('Ann', 1800)\nupdate_player(1, rating=1900)\nassert get_player(1)['rating'] == 1900\ndelete_player(1)\nassert get_player(1) is None and list_player() == []",
			"a, b = add_player('Ann', 1800), add_player('Bob', 1700)\nadd_match(a, b, '1-0')\nadd_match(b, a, '0-1')\nassert points(a) == 2 and points(b) == 0",
			"a, b = add_player('Ann', 1800), add_player('Bob', 1700)\nadd_match(a, b, '1/2')\nadd_match(a, b, '')\nassert points(a) == 0.5 and points(b) == 0.5",
			"a, b, c = add_player('Ann', 1500), add_player('Bob', 1700), add_player('Cid', 1600)\nadd_match(a, b, '1-0')\nassert [tuple(x) for x in standings()] == [('Ann', 1), ('Bob', 0), ('Cid', 0)]",
			"for n, r in (('Ann', 1500), ('Bob', 1700), ('Cid', 1600), ('Dan', 1400), ('Eve', 1300)):\n    add_player(n, r)\nassert [tuple(x) for x in pairings()] == [('Bob', 'Cid'), ('Ann', 'Dan')]",
		}},
	{ID: "library",
		Text: `A lending library. Entities: book (title, copies) and loan (book, member, returned), where book is a book id, member is a name and returned is True or False.
Functions:
available(book_id): the copies not on loan now
lend(book_id, member): makes a loan and returns its id, or None when no copy is available or the member has that book already
give_back(loan_id): marks the loan as returned and returns True; False when it does not exist or was returned already
popular(): the titles of all books, most loans ever first; ties in alphabetical order`,
		Spec: "entity book title:text copies:int\nentity loan book:int member:text returned:bool\nlogic available(book_id)\nlogic lend(book_id, member)\nlogic give_back(loan_id)\nlogic popular()\n",
		Logic: map[string]string{
			"available": "def available(book_id):\n    return get_book(book_id)['copies'] - sum(l['book'] == book_id and not l['returned'] for l in list_loan())\n",
			"lend":      "def lend(book_id, member):\n    if available(book_id) < 1 or any(l['book'] == book_id and l['member'] == member and not l['returned'] for l in list_loan()):\n        return None\n    return add_loan(book_id, member, False)\n",
			"give_back": "def give_back(loan_id):\n    l = get_loan(loan_id)\n    if l is None or l['returned']:\n        return False\n    update_loan(loan_id, returned=True)\n    return True\n",
			"popular":   "def popular():\n    n = {b['id']: sum(l['book'] == b['id'] for l in list_loan()) for b in list_book()}\n    return [b['title'] for b in sorted(list_book(), key=lambda b: (-n[b['id']], b['title']))]\n",
		},
		Tests: []string{
			"assert add_book('Emma', 2) == 1\nassert get_book(1) == {'id': 1, 'title': 'Emma', 'copies': 2}\nassert get_book(9) is None",
			"b = add_book('Emma', 2)\nassert available(b) == 2\nassert lend(b, 'Ann') == 1\nassert available(b) == 1",
			"b = add_book('Emma', 1)\nlend(b, 'Ann')\nassert lend(b, 'Bob') is None\nassert len(list_loan()) == 1",
			"b = add_book('Emma', 5)\nlend(b, 'Ann')\nassert lend(b, 'Ann') is None",
			"b = add_book('Emma', 1)\nn = lend(b, 'Ann')\nassert give_back(n) is True and give_back(n) is False and give_back(99) is False\nassert available(b) == 1 and lend(b, 'Ann') == 2",
			"a, b, c = add_book('Zadig', 9), add_book('Emma', 9), add_book('Dune', 9)\nlend(a, 'Ann')\nlend(a, 'Bob')\nassert popular() == ['Zadig', 'Dune', 'Emma']",
		}},
	{ID: "expenses",
		Text: `Shared expenses of a group. Entities: person (name) and expense (payer, amount), where payer is a person id. Every expense is shared equally by all the people.
Functions:
total(): the sum of all amounts
balance(person_id): what the person paid minus their share of the total, rounded to 2 decimals
debtors(): the names of the people with a negative balance, the largest debt first
settle(): a list of (debtor name, creditor name, amount): while someone owes money, the person with the largest debt pays the one with the largest credit the smaller of the two amounts; amounts rounded to 2 decimals`,
		Spec: "entity person name:text\nentity expense payer:int amount:real\nlogic total()\nlogic balance(person_id)\nlogic debtors()\nlogic settle()\n",
		Logic: map[string]string{
			"total":   "def total():\n    return sum(e['amount'] for e in list_expense())\n",
			"balance": "def balance(person_id):\n    return round(sum(e['amount'] for e in list_expense() if e['payer'] == person_id) - total() / len(list_person()), 2)\n",
			"debtors": "def debtors():\n    return [p['name'] for p in sorted(list_person(), key=lambda p: balance(p['id'])) if balance(p['id']) < 0]\n",
			"settle":  "def settle():\n    b = {p['name']: balance(p['id']) for p in list_person()}\n    out = []\n    while b and min(b.values()) < -0.01:\n        d, c = min(b, key=b.get), max(b, key=b.get)\n        x = round(min(-b[d], b[c]), 2)\n        if x <= 0:\n            break\n        out.append((d, c, x))\n        b[d] = round(b[d] + x, 2)\n        b[c] = round(b[c] - x, 2)\n    return out\n",
		},
		Tests: []string{
			"assert add_person('Ann') == 1\nassert add_expense(1, 30) == 1\nassert get_expense(1) == {'id': 1, 'payer': 1, 'amount': 30}",
			"a, b = add_person('Ann'), add_person('Bob')\nassert total() == 0\nadd_expense(a, 30)\nadd_expense(b, 10)\nassert total() == 40",
			"a, b = add_person('Ann'), add_person('Bob')\nadd_expense(a, 30)\nadd_expense(b, 10)\nassert balance(a) == 10 and balance(b) == -10",
			"a, b, c = add_person('Ann'), add_person('Bob'), add_person('Cid')\nadd_expense(a, 90)\nadd_expense(b, 15)\nassert debtors() == ['Cid', 'Bob']",
			"a, b, c = add_person('Ann'), add_person('Bob'), add_person('Cid')\nadd_expense(a, 90)\nadd_expense(b, 15)\nassert [tuple(x) for x in settle()] == [('Cid', 'Ann', 35), ('Bob', 'Ann', 20)]",
			"add_person('Ann')\nadd_person('Bob')\nassert settle() == [] and debtors() == []",
		}},
}
