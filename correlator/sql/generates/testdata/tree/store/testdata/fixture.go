package fixture

func f(exec func(string)) { exec(`INSERT INTO fixtures (id) VALUES (1)`) }
